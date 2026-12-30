package integration_test

import (
	"github.com/tellor-io/layer/testutil/sample"
	"github.com/tellor-io/layer/x/dispute/keeper"
	disputetypes "github.com/tellor-io/layer/x/dispute/types"
	reportertypes "github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// The 100 TRB fixture has a quote that does not divide evenly by 99.
const defaultFloorFor100TRB = 1_010_102

func (s *IntegrationTestSuite) TestRoundOneCashPayerFloorAndExactFinisher() {
	s.checkRoundOnePayerFloor(false)
}

func (s *IntegrationTestSuite) TestRoundOneBondPayerUsesBackedFloorAndExactFinisher() {
	s.checkRoundOnePayerFloor(true)
}

func (s *IntegrationTestSuite) checkRoundOnePayerFloor(fromBond bool) {
	fx := s.newReportedStake()
	ctx := s.Setup.Ctx
	floor := math.NewInt(defaultFloorFor100TRB)
	opening := fx.stake.Sub(floor).SubRaw(2)
	fund := func() sdk.AccAddress {
		payer := sample.AccAddressBytes()
		if fromBond {
			s.delegate(payer, fx.vals[1], fx.stake)
			s.registerSelfReporter(payer)
		} else {
			s.Setup.MintTokens(payer, fx.stake)
		}
		return payer
	}

	dispute := s.proposeDispute(fx.report, disputetypes.Major, fund(), opening, fromBond)
	s.Require().Equal(uint64(100), dispute.MaxRoundOnePayers)
	server := keeper.NewMsgServerImpl(s.Setup.Disputekeeper)
	add := func(callCtx sdk.Context, payer sdk.AccAddress, amount math.Int) error {
		_, err := server.AddFeeToDispute(callCtx, &disputetypes.MsgAddFeeToDispute{
			Creator: payer.String(), DisputeId: dispute.DisputeId,
			Amount: sdk.NewCoin(s.Setup.Denom, amount), PayFromBond: fromBond,
		})
		return err
	}
	sponsor := fund()
	cacheCtx, _ := ctx.CacheContext()
	s.Require().ErrorIs(add(cacheCtx, sponsor, floor.SubRaw(1)), disputetypes.ErrContributionBelowMinimum)
	_, err := s.Setup.Disputekeeper.DisputeFeePayer.Get(ctx, collections.Join(dispute.DisputeId, sponsor.Bytes()))
	s.Require().ErrorIs(err, collections.ErrNotFound)
	s.Require().NoError(add(ctx, sponsor, floor))
	s.Require().NoError(add(ctx, sponsor, math.OneInt()))
	s.Equal(floor.AddRaw(1), s.payerInfo(dispute.DisputeId, sponsor).Amount)
	stored, err := s.Setup.Disputekeeper.Disputes.Get(ctx, dispute.DisputeId)
	s.Require().NoError(err)
	s.Require().Equal(disputetypes.Prevote, stored.DisputeStatus)
	s.Require().Equal(math.OneInt(), stored.SlashAmount.Sub(stored.FeeTotal))

	finisher := fund()
	s.Require().NoError(add(ctx, finisher, math.OneInt()))
	stored, err = s.Setup.Disputekeeper.Disputes.Get(ctx, dispute.DisputeId)
	s.Require().NoError(err)
	s.Equal(disputetypes.Voting, stored.DisputeStatus)
	s.Equal(math.OneInt(), s.payerInfo(dispute.DisputeId, finisher).Amount)
	if fromBond {
		tracked, err := s.Setup.Reporterkeeper.FeePaidFromStakeByPayer(ctx, stored.HashId, finisher)
		s.Require().NoError(err)
		s.Equal(math.OneInt(), tracked.Total)
	}
}

func (s *IntegrationTestSuite) TestRoundOneBondAdmissionRejectsUnderbackedNominalFloor() {
	fx := s.newReportedStake()
	quote := fx.stake
	floor := math.NewInt(defaultFloorFor100TRB)
	proposer := sample.AccAddressBytes()
	opening := quote.Sub(floor).SubRaw(2)
	s.Setup.MintTokens(proposer, opening)
	dispute := s.proposeDispute(fx.report, disputetypes.Major, proposer, opening, false)

	bondSponsor := sample.AccAddressBytes()
	s.delegate(bondSponsor, fx.vals[1], quote.MulRaw(2))
	s.registerSelfReporter(bondSponsor)
	// Each of the three selectors unbonds a whole number of loya. At the
	// nominal floor the three amounts sum to 1,010,100, two loya short.
	selectors := []sdk.AccAddress{bondSponsor}
	for i := 0; i < 2; i++ {
		selector := sample.AccAddressBytes()
		s.delegate(selector, fx.vals[1], quote.MulRaw(2))
		s.NoError(s.Setup.Reporterkeeper.Selectors.Set(s.Setup.Ctx, selector, reportertypes.NewSelection(bondSponsor, 1)))
		selectors = append(selectors, selector)
	}

	moduleBefore := s.moduleBalance()
	selectorStakeBefore := make([]math.Int, len(selectors))
	for i, selector := range selectors {
		selectorStakeBefore[i] = s.delegationTokens(selector, fx.vals[1])
	}
	cacheCtx, _ := s.Setup.Ctx.CacheContext()
	_, err := keeper.NewMsgServerImpl(s.Setup.Disputekeeper).AddFeeToDispute(cacheCtx, &disputetypes.MsgAddFeeToDispute{
		Creator: bondSponsor.String(), DisputeId: dispute.DisputeId,
		Amount: sdk.NewCoin(s.Setup.Denom, floor), PayFromBond: true,
	})
	s.Require().ErrorIs(err, disputetypes.ErrContributionBelowMinimum)
	s.Equal(moduleBefore, s.moduleBalance())
	stored, err := s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, dispute.DisputeId)
	s.NoError(err)
	s.Equal(opening, stored.FeeTotal)
	_, err = s.Setup.Disputekeeper.DisputeFeePayer.Get(s.Setup.Ctx, collections.Join(dispute.DisputeId, bondSponsor.Bytes()))
	s.ErrorIs(err, collections.ErrNotFound)
	_, err = s.Setup.Reporterkeeper.FeePaidFromStakeByPayer(s.Setup.Ctx, dispute.HashId, bondSponsor)
	s.ErrorIs(err, collections.ErrNotFound)
	for i, selector := range selectors {
		s.Equal(selectorStakeBefore[i], s.delegationTokens(selector, fx.vals[1]))
	}

	// Offering the remaining quote is a from-bond fill. Collection backs
	// 1,010,103 loya, one loya short of the remainder, so the dispute
	// rewrites to the coins on hand and starts voting.
	_, err = keeper.NewMsgServerImpl(s.Setup.Disputekeeper).AddFeeToDispute(s.Setup.Ctx, &disputetypes.MsgAddFeeToDispute{
		Creator: bondSponsor.String(), DisputeId: dispute.DisputeId,
		Amount: sdk.NewCoin(s.Setup.Denom, floor.AddRaw(2)), PayFromBond: true,
	})
	s.Require().NoError(err)
	stored, err = s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, dispute.DisputeId)
	s.Require().NoError(err)
	rewritten := quote.SubRaw(1)
	s.Equal(disputetypes.Voting, stored.DisputeStatus)
	s.Equal(rewritten, stored.FeeTotal)
	s.Equal(rewritten, stored.SlashAmount)
	s.Equal(rewritten, stored.DisputeFee)
	s.Equal(roundOneBurn(rewritten), stored.BurnAmount)
	s.Equal(floor.AddRaw(1), s.payerInfo(dispute.DisputeId, bondSponsor).Amount)
	receipt, err := s.Setup.Reporterkeeper.FeePaidFromStakeByPayer(s.Setup.Ctx, dispute.HashId, bondSponsor)
	s.Require().NoError(err)
	s.Equal(floor.AddRaw(1), receipt.Total)
}
