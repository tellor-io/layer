package integration_test

import (
	"encoding/hex"

	"github.com/tellor-io/layer/testutil/sample"
	"github.com/tellor-io/layer/x/dispute/keeper"
	disputetypes "github.com/tellor-io/layer/x/dispute/types"
	reporterkeeper "github.com/tellor-io/layer/x/reporter/keeper"
	reportertypes "github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

func (s *IntegrationTestSuite) bondPayerWithSelectors(val sdk.ValAddress, stakeEach math.Int, extraSelectors int) (sdk.AccAddress, []sdk.AccAddress) {
	payer := sample.AccAddressBytes()
	s.delegate(payer, val, stakeEach)
	s.registerSelfReporter(payer)
	selectors := []sdk.AccAddress{payer}
	for i := 0; i < extraSelectors; i++ {
		selector := sample.AccAddressBytes()
		s.delegate(selector, val, stakeEach)
		s.NoError(s.Setup.Reporterkeeper.Selectors.Set(s.Setup.Ctx, selector.Bytes(), reportertypes.NewSelection(payer, 1)))
		selectors = append(selectors, selector)
	}
	return payer, selectors
}

func (s *IntegrationTestSuite) probeFromBondCollection(payer sdk.AccAddress, fee math.Int, hashId []byte, isFirstRound bool) math.Int {
	probeCtx, _ := s.Setup.Ctx.CacheContext()
	backed, err := s.Setup.Reporterkeeper.FeeFromReporterStakeActual(probeCtx, payer, fee, hashId, isFirstRound)
	s.NoError(err)
	s.True(backed.IsPositive())
	s.True(backed.LTE(fee))
	return backed
}

func roundOneBurn(fee math.Int) math.Int {
	return math.LegacyNewDecFromInt(fee).Quo(math.LegacyNewDec(20)).TruncateInt()
}

func (s *IntegrationTestSuite) unjailReporter(reporter sdk.AccAddress) {
	_, err := reporterkeeper.NewMsgServerImpl(s.Setup.Reporterkeeper).UnjailReporter(s.Setup.Ctx, &reportertypes.MsgUnjailReporter{
		SignerAddress:   reporter.String(),
		ReporterAddress: reporter.String(),
	})
	s.NoError(err)
	stored, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, reporter)
	s.NoError(err)
	s.False(stored.Jailed)
}

func (s *IntegrationTestSuite) requireRewrittenRoundOneFill(opened disputetypes.Dispute, collected math.Int, payer sdk.AccAddress) {
	s.Equal(disputetypes.Voting, opened.DisputeStatus)
	s.Equal(collected, opened.FeeTotal)
	s.Equal(collected, opened.DisputeFee)
	s.Equal(collected, opened.SlashAmount)
	s.Equal(roundOneBurn(collected), opened.BurnAmount)
	info := s.payerInfo(opened.DisputeId, payer)
	s.Equal(collected, info.Amount)
	s.True(info.FromBond)
}

// A three-selector from-bond open unbonds one loya short of a 100 TRB major quote.
// The fill counts as fully paid: the record is rewritten to the coins collected,
// the reporter is slashed for that amount, and voting starts.
func (s *IntegrationTestSuite) TestFromBondOpenRewritesShortUnbondAndStartsVoting() {
	fx := s.newReportedStake()
	quote := fx.stake
	bondPayer, _ := s.bondPayerWithSelectors(fx.vals[1], math.NewInt(50_000_000), 2)
	hashId := s.Setup.Disputekeeper.HashId(s.Setup.Ctx, fx.report, disputetypes.Major)
	collected := s.probeFromBondCollection(bondPayer, quote, hashId[:], true)
	s.True(collected.LT(quote), "three-selector split should unbond fewer loya than the quote")

	opened := s.proposeDispute(fx.report, disputetypes.Major, bondPayer, quote, true)
	s.requireRewrittenRoundOneFill(opened, collected, bondPayer)
	tracked, err := s.Setup.Reporterkeeper.FeePaidFromStakeByPayer(s.Setup.Ctx, opened.HashId, bondPayer)
	s.NoError(err)
	s.Equal(collected, tracked.Total)
	feePaid, ok := s.disputeEventAttr("new_dispute", opened.DisputeId, "fee_paid")
	s.True(ok)
	s.Equal(collected.String(), feePaid)
	rewritten, ok := s.disputeEventAttr("dispute_fee_rewritten", opened.DisputeId, "collected")
	s.True(ok)
	s.Equal(collected.String(), rewritten)

	reporter, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, fx.reporter)
	s.NoError(err)
	s.True(reporter.Jailed)
	snap, err := s.Setup.Reporterkeeper.DisputedDelegationAmounts.Get(s.Setup.Ctx, opened.HashId)
	s.NoError(err)
	s.Equal(collected, snap.Total)
}

func (s *IntegrationTestSuite) TestFromBondShortOpenAgainstPaysAndUnjails() {
	fx := s.newReportedStake()
	quote := fx.stake
	moduleBefore := s.moduleBalance()
	bondPayer, _ := s.bondPayerWithSelectors(fx.vals[1], math.NewInt(50_000_000), 2)
	opened := s.proposeDispute(fx.report, disputetypes.Major, bondPayer, quote, true)
	s.Equal(disputetypes.Voting, opened.DisputeStatus)
	s.True(opened.FeeTotal.LT(quote))
	s.Equal(opened.FeeTotal, opened.SlashAmount)
	s.Equal(moduleBefore.Add(opened.FeeTotal).Add(opened.SlashAmount), s.moduleBalance())

	s.executeVote(opened, disputetypes.VoteResult_AGAINST)
	executed, err := s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, opened.DisputeId)
	s.NoError(err)
	s.Equal(disputetypes.Resolved, executed.DisputeStatus)
	s.False(executed.PendingExecution)
	s.True(!s.moduleBalance().IsNegative())
	s.unjailReporter(fx.reporter)
}

func (s *IntegrationTestSuite) TestLaterRoundFromBondShortUnbondKeepsRefundSolvent() {
	fx := s.newReportedStake()
	quote := fx.stake
	liquidPayer := sample.AccAddressBytes()
	s.Setup.MintTokens(liquidPayer, quote)
	roundOne := s.proposeDispute(fx.report, disputetypes.Major, liquidPayer, quote, false)
	s.Equal(disputetypes.Voting, roundOne.DisputeStatus)
	s.Equal(quote, roundOne.FeeTotal)

	roundOne.DisputeStatus = disputetypes.Unresolved
	s.NoError(s.Setup.Disputekeeper.Disputes.Set(s.Setup.Ctx, roundOne.DisputeId, roundOne))

	base := math.LegacyNewDecFromInt(roundOne.SlashAmount).Quo(math.LegacyNewDec(20)).TruncateInt()
	roundFee := base.MulRaw(2)
	bondPayer, _ := s.bondPayerWithSelectors(fx.vals[1], math.NewInt(50_000_000), 2)
	collected := s.probeFromBondCollection(bondPayer, roundFee, roundOne.HashId, false)
	s.True(collected.LT(roundFee), "three-selector split should unbond fewer loya than the later-round fee")

	roundTwo := s.proposeDispute(fx.report, disputetypes.Major, bondPayer, roundFee, true)
	s.Equal(uint64(2), roundTwo.DisputeRound)
	s.Equal(disputetypes.Voting, roundTwo.DisputeStatus)
	s.Equal(roundOne.BurnAmount.Add(collected), roundTwo.BurnAmount)
	s.Equal(roundOne.FeeTotal.Add(collected), roundTwo.FeeTotal)
	hasTracker, err := s.Setup.Reporterkeeper.HasFeePaidFromStakeByPayer(s.Setup.Ctx, roundTwo.HashId, bondPayer)
	s.NoError(err)
	s.False(hasTracker)

	s.executeVote(roundTwo, disputetypes.VoteResult_INVALID)
	_, err = keeper.NewMsgServerImpl(s.Setup.Disputekeeper).WithdrawFeeRefund(s.Setup.Ctx, &disputetypes.MsgWithdrawFeeRefund{
		CallerAddress: liquidPayer.String(),
		PayerAddress:  liquidPayer.String(),
		Id:            roundTwo.DisputeId,
	})
	s.NoError(err)
}

func (s *IntegrationTestSuite) TestExactFromBondUnbondRecordsRequestAndSlashes() {
	fx := s.newReportedStake()
	quote := fx.stake
	bondPayer, _ := s.bondPayerWithSelectors(fx.vals[1], quote, 0)
	hashId := s.Setup.Disputekeeper.HashId(s.Setup.Ctx, fx.report, disputetypes.Major)
	collected := s.probeFromBondCollection(bondPayer, quote, hashId[:], true)
	s.Equal(quote, collected)

	opened := s.proposeDispute(fx.report, disputetypes.Major, bondPayer, quote, true)
	s.Equal(disputetypes.Voting, opened.DisputeStatus)
	s.Equal(quote, opened.FeeTotal)
	s.Equal(quote, opened.SlashAmount)
	s.Equal(quote, opened.DisputeFee)
	s.Equal(quote, s.payerInfo(opened.DisputeId, bondPayer).Amount)
	reporter, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, fx.reporter)
	s.NoError(err)
	s.True(reporter.Jailed)
	feePaid, ok := s.disputeEventAttr("new_dispute", opened.DisputeId, "fee_paid")
	s.True(ok)
	s.Equal(quote.String(), feePaid)
	_, rewritten := s.disputeEventAttr("dispute_fee_rewritten", opened.DisputeId, "collected")
	s.False(rewritten)
}

func (s *IntegrationTestSuite) TestFromBondPartialOpenStaysInPrevote() {
	fx := s.newReportedStake()
	quote := fx.stake
	partial := quote.QuoRaw(2)
	bondPayer, _ := s.bondPayerWithSelectors(fx.vals[1], math.NewInt(50_000_000), 2)
	hashId := s.Setup.Disputekeeper.HashId(s.Setup.Ctx, fx.report, disputetypes.Major)
	collected := s.probeFromBondCollection(bondPayer, partial, hashId[:], true)
	s.True(collected.LTE(partial))

	opened := s.proposeDispute(fx.report, disputetypes.Major, bondPayer, partial, true)
	s.Equal(disputetypes.Prevote, opened.DisputeStatus)
	s.Equal(quote, opened.SlashAmount)
	s.Equal(quote, opened.DisputeFee)
	s.Equal(collected, opened.FeeTotal)
	s.Equal(quote.QuoRaw(20), opened.BurnAmount)
	s.Equal(collected, s.payerInfo(opened.DisputeId, bondPayer).Amount)
	reporter, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, fx.reporter)
	s.NoError(err)
	s.False(reporter.Jailed)
}

func (s *IntegrationTestSuite) TestLiquidPartialOpenStaysInPrevote() {
	fx := s.newReportedStake()
	quote := fx.stake
	partial := quote.QuoRaw(2)
	payer := sample.AccAddressBytes()
	s.Setup.MintTokens(payer, partial)

	opened := s.proposeDispute(fx.report, disputetypes.Major, payer, partial, false)
	s.Equal(disputetypes.Prevote, opened.DisputeStatus)
	s.Equal(quote, opened.SlashAmount)
	s.Equal(quote, opened.DisputeFee)
	s.Equal(partial, opened.FeeTotal)
	s.Equal(partial, s.payerInfo(opened.DisputeId, payer).Amount)
	reporter, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, fx.reporter)
	s.NoError(err)
	s.False(reporter.Jailed)
}

func (s *IntegrationTestSuite) TestFromBondFillTopUpRewritesShortUnbondAndStartsVoting() {
	fx := s.newReportedStake()
	quote := fx.stake
	opener := sample.AccAddressBytes()
	opening := quote.QuoRaw(2)
	s.Setup.MintTokens(opener, opening)
	dispute := s.proposeDispute(fx.report, disputetypes.Major, opener, opening, false)
	s.Equal(disputetypes.Prevote, dispute.DisputeStatus)

	remaining := dispute.SlashAmount.Sub(dispute.FeeTotal)
	bondPayer, _ := s.bondPayerWithSelectors(fx.vals[1], math.NewInt(50_000_000), 2)
	collected := s.probeFromBondCollection(bondPayer, remaining, dispute.HashId, true)
	s.True(collected.LT(remaining), "three-selector split should unbond fewer loya than the remaining quote")

	_, err := keeper.NewMsgServerImpl(s.Setup.Disputekeeper).AddFeeToDispute(s.Setup.Ctx, &disputetypes.MsgAddFeeToDispute{
		Creator:     bondPayer.String(),
		DisputeId:   dispute.DisputeId,
		Amount:      sdk.NewCoin(s.Setup.Denom, remaining),
		PayFromBond: true,
	})
	s.NoError(err)

	stored, err := s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, dispute.DisputeId)
	s.NoError(err)
	rewritten := opening.Add(collected)
	s.Equal(disputetypes.Voting, stored.DisputeStatus)
	s.Equal(rewritten, stored.FeeTotal)
	s.Equal(rewritten, stored.DisputeFee)
	s.Equal(rewritten, stored.SlashAmount)
	s.Equal(roundOneBurn(rewritten), stored.BurnAmount)
	s.Equal(collected, s.payerInfo(stored.DisputeId, bondPayer).Amount)
	reporter, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, fx.reporter)
	s.NoError(err)
	s.True(reporter.Jailed)
}

func (s *IntegrationTestSuite) TestFromBondPartialTopUpStaysInPrevote() {
	fx := s.newReportedStake()
	quote := fx.stake
	opener := sample.AccAddressBytes()
	opening := quote.QuoRaw(2)
	s.Setup.MintTokens(opener, opening)
	dispute := s.proposeDispute(fx.report, disputetypes.Major, opener, opening, false)
	s.Equal(disputetypes.Prevote, dispute.DisputeStatus)

	offer := quote.QuoRaw(4)
	s.True(offer.LT(dispute.SlashAmount.Sub(dispute.FeeTotal)))
	s.True(offer.GT(math.NewInt(defaultFloorFor100TRB)))
	bondPayer, _ := s.bondPayerWithSelectors(fx.vals[1], math.NewInt(50_000_000), 2)
	collected := s.probeFromBondCollection(bondPayer, offer, dispute.HashId, true)
	s.True(collected.LTE(offer))
	s.True(collected.GTE(math.NewInt(defaultFloorFor100TRB)))

	_, err := keeper.NewMsgServerImpl(s.Setup.Disputekeeper).AddFeeToDispute(s.Setup.Ctx, &disputetypes.MsgAddFeeToDispute{
		Creator:     bondPayer.String(),
		DisputeId:   dispute.DisputeId,
		Amount:      sdk.NewCoin(s.Setup.Denom, offer),
		PayFromBond: true,
	})
	s.NoError(err)

	stored, err := s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, dispute.DisputeId)
	s.NoError(err)
	s.Equal(disputetypes.Prevote, stored.DisputeStatus)
	s.Equal(quote, stored.SlashAmount)
	s.Equal(quote, stored.DisputeFee)
	s.Equal(opening.Add(collected), stored.FeeTotal)
	s.Equal(collected, s.payerInfo(stored.DisputeId, bondPayer).Amount)
	reporter, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, fx.reporter)
	s.NoError(err)
	s.False(reporter.Jailed)
}

func (s *IntegrationTestSuite) TestFromBondRewriteThenSlashTruncationAdjustsFee() {
	fx := s.newReportedStake()
	quote := fx.stake
	s.leaveReporterSlashable(fx, quote.QuoRaw(2))
	bondPayer, _ := s.bondPayerWithSelectors(fx.vals[1], math.NewInt(50_000_000), 2)
	hashId := s.Setup.Disputekeeper.HashId(s.Setup.Ctx, fx.report, disputetypes.Major)
	collected := s.probeFromBondCollection(bondPayer, quote, hashId[:], true)
	s.True(collected.LT(quote))

	opened := s.proposeDispute(fx.report, disputetypes.Major, bondPayer, quote, true)
	s.Equal(disputetypes.Voting, opened.DisputeStatus)
	snap, err := s.Setup.Reporterkeeper.DisputedDelegationAmounts.Get(s.Setup.Ctx, opened.HashId)
	s.NoError(err)
	s.True(snap.Total.LT(collected), "slash of the rewritten quote should still truncate")
	s.Equal(snap.Total, opened.SlashAmount)
	s.Equal(snap.Total, opened.DisputeFee)
	s.Equal(snap.Total, opened.FeeTotal)
	s.Equal(roundOneBurn(snap.Total), opened.BurnAmount)
	s.requireAdjustedEvent(opened.DisputeId, collected, snap.Total, opened.BurnAmount, map[string]math.Int{
		bondPayer.String(): collected.Sub(s.payerInfo(opened.DisputeId, bondPayer).Amount),
	})
}

func (s *IntegrationTestSuite) TestLegacyFromBondFillRewritesShortUnbondAndStartsVoting() {
	fx := s.newReportedStake()
	quote := fx.stake
	opener := sample.AccAddressBytes()
	opening := quote.SubRaw(4)
	s.Setup.MintTokens(opener, opening)
	dispute := s.proposeDispute(fx.report, disputetypes.Major, opener, opening, false)
	s.Equal(disputetypes.Prevote, dispute.DisputeStatus)
	dispute.MaxRoundOnePayers = 0
	s.NoError(s.Setup.Disputekeeper.Disputes.Set(s.Setup.Ctx, dispute.DisputeId, dispute))

	bondPayer, _ := s.bondPayerWithSelectors(fx.vals[1], math.NewInt(2), 2)
	offer := math.NewInt(4)
	collected := s.probeFromBondCollection(bondPayer, offer, dispute.HashId, true)
	s.True(collected.LT(offer))

	_, err := keeper.NewMsgServerImpl(s.Setup.Disputekeeper).AddFeeToDispute(s.Setup.Ctx, &disputetypes.MsgAddFeeToDispute{
		Creator:     bondPayer.String(),
		DisputeId:   dispute.DisputeId,
		Amount:      sdk.NewCoin(s.Setup.Denom, offer),
		PayFromBond: true,
	})
	s.NoError(err)

	stored, err := s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, dispute.DisputeId)
	s.NoError(err)
	rewritten := opening.Add(collected)
	s.Zero(stored.MaxRoundOnePayers)
	s.Equal(disputetypes.Voting, stored.DisputeStatus)
	s.Equal(rewritten, stored.FeeTotal)
	s.Equal(rewritten, stored.DisputeFee)
	s.Equal(rewritten, stored.SlashAmount)
	s.Equal(roundOneBurn(rewritten), stored.BurnAmount)
	s.Equal(collected, s.payerInfo(stored.DisputeId, bondPayer).Amount)
	receipt, err := s.Setup.Reporterkeeper.FeePaidFromStakeByPayer(s.Setup.Ctx, stored.HashId, bondPayer)
	s.NoError(err)
	s.Equal(collected, receipt.Total)
	reporter, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, fx.reporter)
	s.NoError(err)
	s.True(reporter.Jailed)
}

func (s *IntegrationTestSuite) TestInsufficientFromBondStakeDoesNotOpenDispute() {
	fx := s.newReportedStake()
	quote := fx.stake
	moduleBefore := s.moduleBalance()
	bondPayer, selectors := s.bondPayerWithSelectors(fx.vals[1], math.NewInt(1_000_000), 2)
	stakeBefore := math.ZeroInt()
	for _, selector := range selectors {
		stakeBefore = stakeBefore.Add(s.delegationTokens(selector, fx.vals[1]))
	}
	s.True(stakeBefore.LT(quote))

	disputeID := s.Setup.Disputekeeper.NextDisputeId(s.Setup.Ctx)
	_, err := keeper.NewMsgServerImpl(s.Setup.Disputekeeper).ProposeDispute(s.Setup.Ctx, &disputetypes.MsgProposeDispute{
		Creator:          bondPayer.String(),
		DisputedReporter: fx.report.Reporter,
		ReportMetaId:     fx.report.MetaId,
		ReportQueryId:    hex.EncodeToString(fx.report.QueryId),
		DisputeCategory:  disputetypes.Major,
		Fee:              sdk.NewCoin(s.Setup.Denom, quote),
		PayFromBond:      true,
	})
	s.Error(err)
	s.Contains(err.Error(), "insufficient stake to pay fee")

	_, err = s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, disputeID)
	s.Error(err)
	s.Equal(moduleBefore, s.moduleBalance())
	for _, selector := range selectors {
		s.Equal(math.NewInt(1_000_000), s.delegationTokens(selector, fx.vals[1]))
	}
	reporter, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, fx.reporter)
	s.NoError(err)
	s.False(reporter.Jailed)
}
