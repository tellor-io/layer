package keeper

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	layer "github.com/tellor-io/layer/types"
	"github.com/tellor-io/layer/x/dispute/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// A positive opening payment leaves room for at most maxPayers-2 new partial
// payers at this floor, plus one distinct finisher.
func roundOneMinimumContribution(quote math.Int, maxPayers uint64) (math.Int, error) {
	if maxPayers == 0 { // Dispute opened before the limit was introduced.
		return math.ZeroInt(), nil
	}
	if maxPayers < 2 {
		return math.Int{}, fmt.Errorf("invalid round-one payer limit %d", maxPayers)
	}
	// The caller has a positive outstanding quote. Subtract before division
	// to round up without overflowing a large quote or narrowing maxPayers.
	divisor := math.NewIntFromUint64(maxPayers - 1)
	return quote.SubRaw(1).Quo(divisor).AddRaw(1), nil
}

// Contribute to the first round payment of a proposed dispute if the proposer did not pay the full fee.
func (k msgServer) AddFeeToDispute(goCtx context.Context,
	msg *types.MsgAddFeeToDispute,
) (*types.MsgAddFeeToDisputeResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	sender, err := sdk.AccAddressFromBech32(msg.Creator)
	if err != nil {
		return nil, err
	}
	if msg.Amount.Denom != layer.BondDenom {
		return nil, errors.New("fee must be paid in loya")
	}
	// assert fee is greater than zero
	if msg.Amount.Amount.LTE(math.ZeroInt()) {
		return nil, errors.New("fee must be a positive amount")
	}
	dispute, err := k.Disputes.Get(ctx, msg.DisputeId)
	if err != nil {
		return nil, err
	}
	// if disputed reporter wants to add to fee, they have to use free floating tokens
	if sender.Equals(sdk.MustAccAddressFromBech32(dispute.InitialEvidence.Reporter)) && msg.PayFromBond {
		return nil, errors.New("disputed reporter can't add fee from bond")
	}
	// check if time to add fee has expired
	if ctx.BlockTime().After(dispute.DisputeEndTime) {
		return nil, types.ErrDisputeTimeExpired
	}
	// check if fee has been already met
	if dispute.FeeTotal.GTE(dispute.SlashAmount) {
		return nil, types.ErrDisputeFeeAlreadyMet
	}

	if msg.PayFromBond {
		// stake fees are recorded per report, so an old refund must be claimed before paying again
		unclaimed, err := k.Keeper.HasUnclaimedStakeFee(ctx, dispute.InitialEvidence, dispute.DisputeCategory, sender)
		if err != nil {
			return nil, err
		}
		if unclaimed {
			return nil, types.ErrUnclaimedStakeFeeRefund
		}
	}

	payerKey := collections.Join(dispute.DisputeId, sender.Bytes())
	payer, err := k.DisputeFeePayer.Get(ctx, payerKey)
	isNewPayer := errors.Is(err, collections.ErrNotFound)
	if isNewPayer {
		payer = types.PayerInfo{Amount: math.ZeroInt(), FromBond: msg.PayFromBond}
	} else if err != nil {
		return nil, err
	} else if payer.FromBond != msg.PayFromBond {
		return nil, errors.New("PayFromBond must match previously paid fee origin")
	}

	remaining := dispute.SlashAmount.Sub(dispute.FeeTotal)
	offer := msg.Amount
	if offer.Amount.GT(remaining) {
		offer.Amount = remaining
	}
	minimum := math.ZeroInt()
	if isNewPayer {
		floor, err := roundOneMinimumContribution(dispute.SlashAmount, dispute.MaxRoundOnePayers)
		if err != nil {
			return nil, err
		}
		minimum = math.MinInt(floor, remaining)
	}
	paid, err := k.payRoundOneContribution(ctx, sender, offer, msg.PayFromBond, &dispute, minimum)
	if err != nil {
		return nil, err
	}
	payer.Amount = payer.Amount.Add(paid)

	// set the updated or new payer information
	if err := k.Keeper.DisputeFeePayer.Set(ctx, payerKey, payer); err != nil {
		return nil, err
	}

	dispute.FeeTotal = dispute.FeeTotal.Add(paid)
	// After the existing cap, an offer equal to the remaining quote is a fill.
	fromBondFillAttempt := msg.PayFromBond && offer.Amount.Equal(remaining)
	k.Keeper.rewriteRoundOneFeeToCollectedFill(ctx, &dispute, fromBondFillAttempt)
	if dispute.FeeTotal.Equal(dispute.SlashAmount) {
		if err := k.Keeper.SlashAndJailReporter(ctx, dispute.InitialEvidence, dispute.DisputeCategory, dispute.SlashAmount, dispute.HashId); err != nil {
			return nil, err
		}
		if err := k.Keeper.adjustDisputeFeeToCollectedSlash(ctx, &dispute); err != nil {
			return nil, err
		}
		// begin voting immediately
		dispute.DisputeEndTime = ctx.BlockTime().Add(THREE_DAYS)
		dispute.DisputeStatus = types.Voting
		if err := k.Keeper.SetStartVote(ctx, dispute.DisputeId); err != nil {
			return nil, err
		}
	}
	if err := k.Keeper.Disputes.Set(ctx, dispute.DisputeId, dispute); err != nil {
		return nil, err
	}
	ctx.EventManager().EmitEvents(sdk.Events{
		sdk.NewEvent(
			"fee_added_to_dispute",
			sdk.NewAttribute("payer", msg.Creator),
			sdk.NewAttribute("dispute_id", strconv.FormatUint(dispute.DisputeId, 10)),
			sdk.NewAttribute("amount", paid.String()),
			sdk.NewAttribute("paid_from_bond", strconv.FormatBool(msg.PayFromBond)),
		),
	})
	return &types.MsgAddFeeToDisputeResponse{}, nil
}

// A bonded offer can lose loya when staking converts shares back to tokens.
func (k Keeper) payRoundOneContribution(ctx sdk.Context, payer sdk.AccAddress, offer sdk.Coin, fromBond bool, dispute *types.Dispute, minimum math.Int) (math.Int, error) {
	if offer.Amount.LT(minimum) {
		return math.Int{}, types.ErrContributionBelowMinimum.Wrapf("offered %s loya, need %s", offer.Amount, minimum)
	}
	paid, err := k.collectDisputeFee(ctx, payer, offer, fromBond, dispute.HashId, true)
	if err != nil {
		return math.Int{}, err
	}
	if fromBond {
		// After the existing cap, an offer equal to the remaining quote is a fill.
		remaining := dispute.SlashAmount.Sub(dispute.FeeTotal)
		fromBondFillAttempt := offer.Amount.Equal(remaining)
		if fromBondFillAttempt {
			// A fill that passed the stake check may finish even if rounding
			// collected less than remaining. Collecting nothing still fails.
			if paid.IsNil() || !paid.IsPositive() {
				return math.Int{}, types.ErrContributionBelowMinimum.Wrapf("collected %s loya, need a positive amount", paid)
			}
		} else if paid.LT(minimum) {
			return math.Int{}, types.ErrContributionBelowMinimum.Wrapf("collected %s loya, need %s", paid, minimum)
		}
	}
	return paid, nil
}
