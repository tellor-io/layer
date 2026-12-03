package integration_test

import (
	"encoding/hex"
	"time"

	"github.com/tellor-io/layer/testutil"
	layertypes "github.com/tellor-io/layer/types"
	"github.com/tellor-io/layer/utils"
	"github.com/tellor-io/layer/x/dispute"
	"github.com/tellor-io/layer/x/dispute/keeper"
	"github.com/tellor-io/layer/x/dispute/types"
	oracletypes "github.com/tellor-io/layer/x/oracle/types"
	reportertypes "github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// proposeWarning sends a warning dispute on the report and returns the error, if any.
func (s *IntegrationTestSuite) proposeWarning(report oracletypes.MicroReport, creator sdk.AccAddress, fee math.Int, fromStake bool) error {
	_, err := keeper.NewMsgServerImpl(s.Setup.Disputekeeper).ProposeDispute(s.Setup.Ctx, &types.MsgProposeDispute{
		Creator:          creator.String(),
		DisputedReporter: report.Reporter,
		ReportMetaId:     report.MetaId,
		ReportQueryId:    hex.EncodeToString(report.QueryId),
		Fee:              sdk.NewCoin(s.Setup.Denom, fee),
		DisputeCategory:  types.Warning,
		PayFromBond:      fromStake,
	})
	return err
}

// expireUnpaidDispute moves time past the one-day fee window and checks the dispute expired.
func (s *IntegrationTestSuite) expireUnpaidDispute(disputeID uint64) {
	s.T().Helper()
	s.Setup.Ctx = s.Setup.Ctx.WithBlockTime(s.Setup.Ctx.BlockTime().Add(24*time.Hour + time.Second))
	s.NoError(dispute.CheckOpenDisputesForExpiration(s.Setup.Ctx, s.Setup.Disputekeeper))
	expired, err := s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, disputeID)
	s.NoError(err)
	s.Equal(types.Failed, expired.DisputeStatus)
	s.False(expired.Open)
}

// setupExpiredDisputeFixture stores a report by one reporter and returns a second account that can pay fees from stake.
func (s *IntegrationTestSuite) setupExpiredDisputeFixture() (report oracletypes.MicroReport, stakedPayer sdk.AccAddress) {
	s.T().Helper()
	s.Setup.Ctx = s.Setup.Ctx.WithBlockTime(time.Now()).WithBlockHeight(10)

	valAccs, _, _ := s.createValidatorAccs([]uint64{100, 200})
	reporter, stakedPayer := valAccs[0], valAccs[1]
	for _, acc := range valAccs {
		s.NoError(s.Setup.Reporterkeeper.Reporters.Set(s.Setup.Ctx, acc, reportertypes.NewReporter(reportertypes.DefaultMinCommissionRate, math.OneInt(), "reporter_moniker")))
		s.NoError(s.Setup.Reporterkeeper.Selectors.Set(s.Setup.Ctx, acc, reportertypes.NewSelection(acc, 1)))
	}

	queryId := utils.QueryIDFromData(btcQueryData)
	stake, err := s.Setup.Reporterkeeper.ReporterStake(s.Setup.Ctx, reporter, queryId)
	s.NoError(err)
	report = oracletypes.MicroReport{
		Reporter:        reporter.String(),
		Power:           uint64(sdk.TokensToConsensusPower(stake, sdk.DefaultPowerReduction)),
		QueryId:         queryId,
		QueryType:       "SpotPrice",
		AggregateMethod: "weighted-median",
		Value:           testutil.EncodeValue(1.00),
		Timestamp:       s.Setup.Ctx.BlockTime(),
		Cyclelist:       true,
		BlockNumber:     uint64(s.Setup.Ctx.BlockHeight()),
		MetaId:          1,
	}
	s.NoError(s.Setup.Oraclekeeper.Reports.Set(s.Setup.Ctx, collections.Join3(report.QueryId, reporter.Bytes(), report.MetaId), report))
	return report, stakedPayer
}

// A dispute that expired unpaid must not stop a real dispute on the same report.
func (s *IntegrationTestSuite) TestProposeDispute_FreshAfterExpired() {
	report, _ := s.setupExpiredDisputeFixture()
	msgServer := keeper.NewMsgServerImpl(s.Setup.Disputekeeper)
	fullFee, err := s.Setup.Disputekeeper.GetDisputeFee(s.Setup.Ctx, report, types.Warning)
	s.NoError(err)
	s.True(fullFee.GT(layertypes.OnePercent))

	// someone opens the dispute with only the minimum fee and never pays the rest
	blocker := s.newKeysWithTokens()
	s.NoError(s.proposeWarning(report, blocker, layertypes.OnePercent, false))
	unpaid, err := s.Setup.Disputekeeper.GetDisputeByReporter(s.Setup.Ctx, report, types.Warning)
	s.NoError(err)
	s.Equal(types.Prevote, unpaid.DisputeStatus)
	s.expireUnpaidDispute(unpaid.DisputeId)

	// a real dispute on the same report now goes through as a fresh one
	disputer := s.newKeysWithTokens()
	s.Setup.MintTokens(disputer, fullFee)
	s.NoError(s.proposeWarning(report, disputer, fullFee, false))
	fresh, err := s.Setup.Disputekeeper.GetDisputeByReporter(s.Setup.Ctx, report, types.Warning)
	s.NoError(err)
	s.NotEqual(unpaid.DisputeId, fresh.DisputeId)
	s.Equal(types.Voting, fresh.DisputeStatus)
	s.True(fresh.Open)
	s.Equal(uint64(1), fresh.DisputeRound)

	// the expired dispute is untouched and its fee can still be claimed back
	expired, err := s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, unpaid.DisputeId)
	s.NoError(err)
	s.Equal(types.Failed, expired.DisputeStatus)
	before := s.Setup.Bankkeeper.GetBalance(s.Setup.Ctx, blocker, s.Setup.Denom).Amount
	_, err = msgServer.WithdrawFeeRefund(s.Setup.Ctx, &types.MsgWithdrawFeeRefund{
		CallerAddress: blocker.String(),
		PayerAddress:  blocker.String(),
		Id:            unpaid.DisputeId,
	})
	s.NoError(err)
	after := s.Setup.Bankkeeper.GetBalance(s.Setup.Ctx, blocker, s.Setup.Denom).Amount
	s.Equal(layertypes.OnePercent, after.Sub(before))

	// the fresh dispute is live, so another one on the same report is still refused
	s.Error(s.proposeWarning(report, s.newKeysWithTokens(), layertypes.OnePercent, false))
}

// Paying a fresh dispute from stake is refused until the old from-stake refund is claimed.
func (s *IntegrationTestSuite) TestProposeDispute_StakeFeeNeedsOldRefundClaimed() {
	report, payer := s.setupExpiredDisputeFixture()
	msgServer := keeper.NewMsgServerImpl(s.Setup.Disputekeeper)
	fullFee, err := s.Setup.Disputekeeper.GetDisputeFee(s.Setup.Ctx, report, types.Warning)
	s.NoError(err)

	// the payer opens a dispute from stake with the minimum fee and it expires
	s.NoError(s.proposeWarning(report, payer, layertypes.OnePercent, true))
	unpaid, err := s.Setup.Disputekeeper.GetDisputeByReporter(s.Setup.Ctx, report, types.Warning)
	s.NoError(err)
	s.expireUnpaidDispute(unpaid.DisputeId)

	// paying from stake again would mix the two payments into one record
	s.ErrorIs(s.proposeWarning(report, payer, fullFee, true), types.ErrUnclaimedStakeFeeRefund)
	newest, err := s.Setup.Disputekeeper.GetDisputeByReporter(s.Setup.Ctx, report, types.Warning)
	s.NoError(err)
	s.Equal(unpaid.DisputeId, newest.DisputeId)

	// anyone can claim the old refund for the payer, and then the fresh dispute goes through
	_, err = msgServer.WithdrawFeeRefund(s.Setup.Ctx, &types.MsgWithdrawFeeRefund{
		CallerAddress: s.newKeysWithTokens().String(),
		PayerAddress:  payer.String(),
		Id:            unpaid.DisputeId,
	})
	s.NoError(err)
	s.NoError(s.proposeWarning(report, payer, fullFee, true))
	fresh, err := s.Setup.Disputekeeper.GetDisputeByReporter(s.Setup.Ctx, report, types.Warning)
	s.NoError(err)
	s.NotEqual(unpaid.DisputeId, fresh.DisputeId)
	s.Equal(types.Voting, fresh.DisputeStatus)

	// the stake record now holds only the fresh dispute's fee
	paid, err := s.Setup.Disputekeeper.DisputeFeePayer.Get(s.Setup.Ctx, collections.Join(fresh.DisputeId, payer.Bytes()))
	s.NoError(err)
	record, err := s.Setup.Reporterkeeper.FeePaidFromStakeByPayer(s.Setup.Ctx, fresh.HashId, payer)
	s.NoError(err)
	s.Equal(paid.Amount, record.Total)
}

// Topping up a fresh dispute from stake follows the same rule.
func (s *IntegrationTestSuite) TestAddFeeToDispute_StakeFeeNeedsOldRefundClaimed() {
	report, payer := s.setupExpiredDisputeFixture()
	msgServer := keeper.NewMsgServerImpl(s.Setup.Disputekeeper)

	// the payer opens a dispute from stake with the minimum fee and it expires
	s.NoError(s.proposeWarning(report, payer, layertypes.OnePercent, true))
	unpaid, err := s.Setup.Disputekeeper.GetDisputeByReporter(s.Setup.Ctx, report, types.Warning)
	s.NoError(err)
	s.expireUnpaidDispute(unpaid.DisputeId)

	// someone else opens a fresh dispute and pays part of the fee
	s.NoError(s.proposeWarning(report, s.newKeysWithTokens(), layertypes.OnePercent, false))
	fresh, err := s.Setup.Disputekeeper.GetDisputeByReporter(s.Setup.Ctx, report, types.Warning)
	s.NoError(err)
	s.NotEqual(unpaid.DisputeId, fresh.DisputeId)
	s.Equal(types.Prevote, fresh.DisputeStatus)

	// a new payer has to add at least a minimum share, so the payer covers the rest of the fee
	topUp := &types.MsgAddFeeToDispute{
		Creator:     payer.String(),
		DisputeId:   fresh.DisputeId,
		Amount:      sdk.NewCoin(s.Setup.Denom, fresh.SlashAmount.Sub(fresh.FeeTotal)),
		PayFromBond: true,
	}
	_, err = msgServer.AddFeeToDispute(s.Setup.Ctx, topUp)
	s.ErrorIs(err, types.ErrUnclaimedStakeFeeRefund)

	// once the old refund is claimed the top-up from stake is accepted
	_, err = msgServer.WithdrawFeeRefund(s.Setup.Ctx, &types.MsgWithdrawFeeRefund{
		CallerAddress: payer.String(),
		PayerAddress:  payer.String(),
		Id:            unpaid.DisputeId,
	})
	s.NoError(err)
	_, err = msgServer.AddFeeToDispute(s.Setup.Ctx, topUp)
	s.NoError(err)

	// the stake record now holds only the fresh dispute's fee
	paid, err := s.Setup.Disputekeeper.DisputeFeePayer.Get(s.Setup.Ctx, collections.Join(fresh.DisputeId, payer.Bytes()))
	s.NoError(err)
	s.True(paid.Amount.IsPositive())
	record, err := s.Setup.Reporterkeeper.FeePaidFromStakeByPayer(s.Setup.Ctx, fresh.HashId, payer)
	s.NoError(err)
	s.Equal(paid.Amount, record.Total)
}
