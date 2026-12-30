package keeper_test

import (
	"encoding/hex"
	"fmt"
	gomath "math"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/tellor-io/layer/testutil/sample"
	"github.com/tellor-io/layer/x/dispute/keeper"
	"github.com/tellor-io/layer/x/dispute/types"
	oracletypes "github.com/tellor-io/layer/x/oracle/types"
	reportertypes "github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

func report(ctx sdk.Context) oracletypes.MicroReport {
	return oracletypes.MicroReport{
		Reporter:    sample.AccAddressBytes().String(),
		Power:       uint64(1),
		QueryId:     []byte{},
		Value:       "0x",
		Timestamp:   ctx.BlockTime().Add(-1 * 24 * time.Hour), // 1 day old
		BlockNumber: 1,
	}
}

func (s *KeeperTestSuite) dispute(ctx sdk.Context) types.Dispute {
	report := report(ctx)
	hash := s.disputeKeeper.HashId(ctx, report, types.Warning)
	return types.Dispute{
		HashId:           hash[:],
		DisputeId:        1,
		DisputeCategory:  types.Warning,
		DisputeFee:       math.ZeroInt(),
		InitialEvidence:  report,
		Open:             true,
		SlashAmount:      math.NewInt(10000),
		BurnAmount:       math.NewInt(500),
		DisputeEndTime:   ctx.BlockTime().Add(24 * time.Hour),
		DisputeStartTime: ctx.BlockTime().Add(-1 * 24 * time.Hour),
	}
}

func (s *KeeperTestSuite) TestGetOpenDisputes() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	res, err := s.disputeKeeper.GetOpenDisputes(s.ctx)
	s.Nil(err)
	s.Equal([]uint64{}, res)

	dispute := s.dispute(s.ctx)
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	open, err := s.disputeKeeper.GetOpenDisputes(s.ctx)
	s.NoError(err)
	s.Len(open, 1)
	s.Equal([]uint64{dispute.DisputeId}, open)

	dispute.DisputeId = 2
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	open, err = s.disputeKeeper.GetOpenDisputes(s.ctx)
	s.NoError(err)
	s.Len(open, 2)
	s.Equal([]uint64{1, 2}, open)

	dispute.DisputeId = 3
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	open, err = s.disputeKeeper.GetOpenDisputes(s.ctx)
	s.NoError(err)
	s.Len(open, 3)
	s.Equal([]uint64{1, 2, 3}, open)

	s.NoError(s.disputeKeeper.CloseDispute(s.ctx, 2))
	open, err = s.disputeKeeper.GetOpenDisputes(s.ctx)
	s.NoError(err)
	s.Len(open, 2)
	s.Equal([]uint64{1, 3}, open)
}

func (s *KeeperTestSuite) TestGetDisputeByReporter() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	dispute := s.dispute(s.ctx)
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))

	disputeByReporter, err := s.disputeKeeper.GetDisputeByReporter(s.ctx, dispute.InitialEvidence, types.Warning)
	s.NoError(err)
	s.Equal(dispute.DisputeId, disputeByReporter.DisputeId)

	dispute.DisputeId = 2
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))

	disputeByReporter, err = s.disputeKeeper.GetDisputeByReporter(s.ctx, dispute.InitialEvidence, types.Warning)
	s.NoError(err)
	s.Equal(uint64(2), disputeByReporter.DisputeId)
}

func (s *KeeperTestSuite) TestNextDisputeId() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	dispute := s.dispute(s.ctx)
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	s.Equal(uint64(2), s.disputeKeeper.NextDisputeId(s.ctx))
	dispute.DisputeId = 2
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	s.Equal(uint64(3), s.disputeKeeper.NextDisputeId(s.ctx))
	dispute.DisputeId = 3
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	s.Equal(uint64(4), s.disputeKeeper.NextDisputeId(s.ctx))
	dispute.DisputeId = 4
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	s.Equal(uint64(5), s.disputeKeeper.NextDisputeId(s.ctx))
}

func (s *KeeperTestSuite) TestHashId() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	hashId := s.disputeKeeper.HashId(s.ctx, report(s.ctx), types.Warning)
	s.Len(hashId, 32)
}

func (s *KeeperTestSuite) TestReporterKey() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	report := report(s.ctx)
	hash := s.disputeKeeper.HashId(s.ctx, report, types.Warning)
	expectedKey := fmt.Sprintf("%s:%x", report.Reporter, hash) // Replace with the expected key

	result := s.disputeKeeper.ReporterKey(s.ctx, report, types.Warning)

	s.Equal(expectedKey, result)
}

func (s *KeeperTestSuite) TestSetNewDispute() types.MsgProposeDispute {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	report := report(s.ctx)
	creator := sample.AccAddressBytes()
	disputeMsg := types.MsgProposeDispute{
		Creator:          creator.String(),
		DisputedReporter: report.Reporter,
		ReportMetaId:     report.MetaId,
		ReportQueryId:    hex.EncodeToString(report.QueryId),
		DisputeCategory:  types.Warning,
		Fee:              sdk.NewCoin("loya", math.NewInt(1000)),
		PayFromBond:      false,
	}

	// mock dependency modules
	s.bankKeeper.On("HasBalance", s.ctx, sdk.MustAccAddressFromBech32(disputeMsg.Creator), disputeMsg.Fee).Return(true)
	s.bankKeeper.On("SendCoinsFromAccountToModule", s.ctx, sdk.MustAccAddressFromBech32(disputeMsg.Creator), types.ModuleName, sdk.NewCoins(disputeMsg.Fee)).Return(nil)
	s.reporterKeeper.On("TotalReporterPower", s.ctx).Return(math.NewInt(1), nil)
	s.oracleKeeper.On("GetTotalTips", s.ctx).Return(math.NewInt(1), nil)
	s.oracleKeeper.On("ValidateMicroReportExists", s.ctx, mock.Anything, mock.Anything, mock.Anything).Return(true, nil)
	s.NoError(s.disputeKeeper.SetNewDispute(s.ctx, creator, disputeMsg, &report))

	return disputeMsg
}

func (s *KeeperTestSuite) TestSetNewDisputeFromBondShortPartialStaysInPrevote() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	rep := report(s.ctx)
	creator := sample.AccAddressBytes()
	quote, err := s.disputeKeeper.GetDisputeFee(s.ctx, rep, types.Warning)
	s.NoError(err)
	fee := sdk.NewCoin("loya", math.NewInt(1000))
	s.True(fee.Amount.LT(quote))
	collected := math.NewInt(999)
	disputeMsg := types.MsgProposeDispute{
		Creator:          creator.String(),
		DisputedReporter: rep.Reporter,
		ReportMetaId:     rep.MetaId,
		ReportQueryId:    hex.EncodeToString(rep.QueryId),
		DisputeCategory:  types.Warning,
		Fee:              fee,
		PayFromBond:      true,
	}

	s.reporterKeeper.On("FeeFromReporterStakeActual", s.ctx, creator, fee.Amount, mock.Anything, true).Return(collected, nil)
	s.NoError(s.disputeKeeper.SetNewDispute(s.ctx, creator, disputeMsg, &rep))

	dispute, err := s.disputeKeeper.Disputes.Get(s.ctx, 1)
	s.NoError(err)
	s.Equal(collected, dispute.FeeTotal)
	s.Equal(quote, dispute.SlashAmount)
	s.Equal(quote, dispute.DisputeFee)
	s.Equal(types.Prevote, dispute.DisputeStatus)
	info, err := s.disputeKeeper.DisputeFeePayer.Get(s.ctx, collections.Join(uint64(1), creator.Bytes()))
	s.NoError(err)
	s.Equal(collected, info.Amount)
	s.True(info.FromBond)
	s.reporterKeeper.AssertNotCalled(s.T(), "FeefromReporterStake", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	s.reporterKeeper.AssertNotCalled(s.T(), "JailReporter", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func (s *KeeperTestSuite) TestSetNewDisputeFromBondShortFillRewritesAndStartsVoting() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	rep := report(s.ctx)
	creator := sample.AccAddressBytes()
	quote, err := s.disputeKeeper.GetDisputeFee(s.ctx, rep, types.Warning)
	s.NoError(err)
	fee := sdk.NewCoin("loya", quote)
	collected := quote.SubRaw(1)
	burn := math.LegacyNewDecFromInt(collected).Quo(math.LegacyNewDec(20)).TruncateInt()
	disputeMsg := types.MsgProposeDispute{
		Creator:          creator.String(),
		DisputedReporter: rep.Reporter,
		ReportMetaId:     rep.MetaId,
		ReportQueryId:    hex.EncodeToString(rep.QueryId),
		DisputeCategory:  types.Warning,
		Fee:              fee,
		PayFromBond:      true,
	}

	reporterAcc := sdk.MustAccAddressFromBech32(rep.Reporter)
	s.reporterKeeper.On("FeeFromReporterStakeActual", s.ctx, creator, fee.Amount, mock.Anything, true).Return(collected, nil)
	s.oracleKeeper.On("FlagAggregateReport", s.ctx, rep).Return(nil)
	s.reporterKeeper.On("EscrowReporterStake", s.ctx, reporterAcc, rep.Power, rep.BlockNumber, collected, keeper.StakeSnapshotOf(rep), mock.Anything).Return(nil)
	s.reporterKeeper.On("JailReporter", s.ctx, reporterAcc, uint64(0), rep.BlockNumber, keeper.StakeSnapshotOf(rep), mock.Anything).Return(nil)
	s.reporterKeeper.On("DisputedDelegationTotal", s.ctx, mock.Anything).Return(collected, nil)
	s.NoError(s.disputeKeeper.SetNewDispute(s.ctx, creator, disputeMsg, &rep))

	dispute, err := s.disputeKeeper.Disputes.Get(s.ctx, 1)
	s.NoError(err)
	s.Equal(collected, dispute.FeeTotal)
	s.Equal(collected, dispute.SlashAmount)
	s.Equal(collected, dispute.DisputeFee)
	s.Equal(burn, dispute.BurnAmount)
	s.Equal(types.Voting, dispute.DisputeStatus)
	info, err := s.disputeKeeper.DisputeFeePayer.Get(s.ctx, collections.Join(uint64(1), creator.Bytes()))
	s.NoError(err)
	s.Equal(collected, info.Amount)
	s.True(info.FromBond)
	s.reporterKeeper.AssertCalled(s.T(), "JailReporter", s.ctx, reporterAcc, uint64(0), rep.BlockNumber, keeper.StakeSnapshotOf(rep), mock.Anything)
}

// TestSetNewDisputeSlashShortfallDiscardsCache runs a fully funded dispute on a
// cache. Escrow collects nothing and returns ErrReporterSlashShortfall. The
// cache is dropped, and the parent store keeps neither the dispute nor the fee
// payer. JailReporter does not run.
func (s *KeeperTestSuite) TestSetNewDisputeSlashShortfallDiscardsCache() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	rep := report(s.ctx)
	creator := sample.AccAddressBytes()
	reporterAcc := sdk.MustAccAddressFromBech32(rep.Reporter)
	fee := sdk.NewCoin("loya", math.NewInt(10_000))
	disputeMsg := types.MsgProposeDispute{
		Creator:          creator.String(),
		DisputedReporter: rep.Reporter,
		ReportMetaId:     rep.MetaId,
		ReportQueryId:    hex.EncodeToString(rep.QueryId),
		DisputeCategory:  types.Warning,
		Fee:              fee,
		PayFromBond:      false,
	}

	cacheCtx, _ := s.ctx.CacheContext()
	s.bankKeeper.On("HasBalance", cacheCtx, creator, fee).Return(true)
	s.bankKeeper.On("SendCoinsFromAccountToModule", cacheCtx, creator, types.ModuleName, sdk.NewCoins(fee)).Return(nil)
	s.oracleKeeper.On("FlagAggregateReport", cacheCtx, rep).Return(nil)
	s.reporterKeeper.On(
		"EscrowReporterStake",
		cacheCtx,
		reporterAcc,
		rep.Power,
		rep.BlockNumber,
		math.NewInt(10_000),
		keeper.StakeSnapshotOf(rep),
		mock.Anything,
	).Return(reportertypes.ErrReporterSlashShortfall)

	err := s.disputeKeeper.SetNewDispute(cacheCtx, creator, disputeMsg, &rep)
	s.ErrorIs(err, reportertypes.ErrReporterSlashShortfall)

	has, err := s.disputeKeeper.Disputes.Has(s.ctx, 1)
	s.NoError(err)
	s.False(has)
	has, err = s.disputeKeeper.DisputeFeePayer.Has(s.ctx, collections.Join(uint64(1), creator.Bytes()))
	s.NoError(err)
	s.False(has)
	s.reporterKeeper.AssertNotCalled(s.T(), "JailReporter", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func (s *KeeperTestSuite) TestSlashAndJailReporter() {
	s.ctx = s.ctx.WithBlockTime(time.Unix(1696516597, 0))
	report := report(s.ctx)
	// The report says which stake snapshot backed it, and slashing must use exactly that one.
	report.StakeSnapshotBlock, report.StakeSnapshotVersion = 1, 9
	dispute := s.dispute(s.ctx)
	reporterAcc := sdk.MustAccAddressFromBech32(report.Reporter)
	backing := reportertypes.StakeSnapshotRef{Block: 1, Version: 9}
	s.reporterKeeper.On("EscrowReporterStake", s.ctx, reporterAcc, report.Power, uint64(1), dispute.SlashAmount, backing, dispute.HashId).Return(nil)
	s.reporterKeeper.On("JailReporter", s.ctx, reporterAcc, uint64(0), report.BlockNumber, backing, dispute.HashId).Return(nil)
	s.oracleKeeper.On("FlagAggregateReport", s.ctx, report).Return(nil)
	s.NoError(s.disputeKeeper.SlashAndJailReporter(s.ctx, report, dispute.DisputeCategory, dispute.SlashAmount, dispute.HashId))
}

func (s *KeeperTestSuite) TestSlashAndJailReporterEscrowsSlashAmount() {
	s.ctx = s.ctx.WithBlockTime(time.Unix(1696516597, 0))
	report := report(s.ctx)
	report.StakeSnapshotBlock, report.StakeSnapshotVersion = 1, 9
	dispute := s.dispute(s.ctx)
	dispute.DisputeCategory = types.Minor
	// A rewritten quote is below the Minor category slash of 50,000 loya.
	dispute.SlashAmount = math.NewInt(49_997)
	reporterAcc := sdk.MustAccAddressFromBech32(report.Reporter)
	backing := reportertypes.StakeSnapshotRef{Block: 1, Version: 9}
	s.reporterKeeper.On("EscrowReporterStake", s.ctx, reporterAcc, report.Power, uint64(1), dispute.SlashAmount, backing, dispute.HashId).Return(nil)
	s.reporterKeeper.On("JailReporter", s.ctx, reporterAcc, uint64(600), report.BlockNumber, backing, dispute.HashId).Return(nil)
	s.oracleKeeper.On("FlagAggregateReport", s.ctx, report).Return(nil)
	s.NoError(s.disputeKeeper.SlashAndJailReporter(s.ctx, report, dispute.DisputeCategory, dispute.SlashAmount, dispute.HashId))
}

func (s *KeeperTestSuite) TestJailReporter() {
	reporterAcc := sample.AccAddressBytes()
	s.reporterKeeper.On("JailReporter", s.ctx, reporterAcc, uint64(0), uint64(0), mock.Anything, mock.Anything).Return(nil)
	s.NoError(s.disputeKeeper.JailReporter(s.ctx, reporterAcc, uint64(0), uint64(0), reportertypes.StakeSnapshotRef{}, nil))
}

func (s *KeeperTestSuite) TestGetSlashPercentageAndJailDuration() {
	testCases := []struct {
		name                    string
		cat                     types.DisputeCategory
		expectedSlashPercentage math.Int
		expectedJailTime        uint64
	}{
		{
			name:                    "Warning",
			cat:                     types.Warning,
			expectedSlashPercentage: math.NewInt(10000),
			expectedJailTime:        0,
		},
		{
			name:                    "Minor",
			cat:                     types.Minor,
			expectedSlashPercentage: math.NewInt(50000),
			expectedJailTime:        600,
		},
		{
			name:                    "Major",
			cat:                     types.Major,
			expectedSlashPercentage: math.NewInt(1000000),
			expectedJailTime:        gomath.MaxInt64,
		},
		{
			name: "Severe",
			cat:  4,
		},
	}
	s.oracleKeeper.On("FlagAggregateReport", s.ctx, report(s.ctx)).Return(nil)

	for _, tc := range testCases {
		s.Run(tc.name, func() {
			slashAmount, jailTime, err := keeper.GetSlashPercentageAndJailDuration(tc.cat)
			if tc.name == "Severe" {
				s.Error(err, types.ErrInvalidDisputeCategory)
			} else {
				s.NoError(err)
				s.Equal(tc.expectedSlashPercentage, slashAmount)
				s.Equal(tc.expectedJailTime, jailTime)
			}
		})
	}
}

func (s *KeeperTestSuite) TestGetDisputeFee() {
	rep := report(s.ctx)
	rep.Power = 0
	disputeFee, err := s.disputeKeeper.GetDisputeFee(s.ctx, rep, types.Warning)
	s.NoError(err)
	s.Equal(math.ZeroInt(), disputeFee)

	rep.Power = 1
	disputeFee, err = s.disputeKeeper.GetDisputeFee(s.ctx, rep, types.Warning)
	s.NoError(err)
	s.Equal(math.NewInt(10000), disputeFee)

	rep.Power = 2
	disputeFee, err = s.disputeKeeper.GetDisputeFee(s.ctx, rep, types.Warning)
	s.NoError(err)
	s.Equal(math.NewInt(20000), disputeFee)

	rep.Power = 3
	disputeFee, err = s.disputeKeeper.GetDisputeFee(s.ctx, rep, types.Warning)
	s.NoError(err)
	s.Equal(math.NewInt(30000), disputeFee)

	rep.Power = 4
	disputeFee, err = s.disputeKeeper.GetDisputeFee(s.ctx, rep, types.Minor)
	s.NoError(err)
	s.Equal(math.NewInt(200000), disputeFee)

	// major
	disputeFee, err = s.disputeKeeper.GetDisputeFee(s.ctx, rep, types.Major)
	s.NoError(err)
	s.Equal(math.NewInt(4000000), disputeFee)
}

func (s *KeeperTestSuite) TestAddDisputeRound() {
	msg := s.TestSetNewDispute()
	sender := sdk.MustAccAddressFromBech32(msg.Creator)
	dispute, err := s.disputeKeeper.Disputes.Get(s.ctx, 1)
	s.NoError(err)

	dispute.DisputeStatus = types.Unresolved
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))

	fee := sdk.NewCoin("loya", math.NewInt(10))
	s.bankKeeper.On("HasBalance", s.ctx, sender, fee).Return(true)
	s.bankKeeper.On("SendCoinsFromAccountToModule", s.ctx, sender, types.ModuleName, sdk.NewCoins(fee)).Return(nil)
	s.oracleKeeper.On("FlagAggregateReport", s.ctx, report(s.ctx)).Return(nil)
	// AddDisputeRound re-snapshots BlockInfo for the stable HashId as a voter
	// denominator for the new round.
	s.reporterKeeper.On("TotalReporterPower", s.ctx).Return(math.NewInt(1), nil)
	s.oracleKeeper.On("GetTotalTips", s.ctx).Return(math.NewInt(1), nil)
	s.NoError(s.disputeKeeper.AddDisputeRound(s.ctx, sender, dispute, msg))

	dispute1, err := s.disputeKeeper.Disputes.Get(s.ctx, 1)
	s.NoError(err)
	s.Equal(types.Unresolved, dispute1.DisputeStatus)
	s.True(!dispute1.Open)
	s.Equal(uint64(1), dispute1.DisputeRound)
	// attempt to start a new round for a closed dispute
	s.Error(s.disputeKeeper.AddDisputeRound(s.ctx, sender, dispute1, msg), "can't start a new round for this dispute 1; dispute closed")

	dispute2, err := s.disputeKeeper.Disputes.Get(s.ctx, 2)
	s.NoError(err)
	s.Equal(types.Voting, dispute2.DisputeStatus)
	s.Equal(dispute1.HashId, dispute2.HashId)
	s.True(dispute2.Open)
	s.Equal(uint64(2), dispute2.DisputeRound)

	blockInfo, err := s.disputeKeeper.BlockInfo.Get(s.ctx, dispute2.HashId)
	s.NoError(err)
	s.Equal(math.NewInt(1), blockInfo.TotalReporterPower)
	s.Equal(math.NewInt(1), blockInfo.TotalUserTips)
}

func (s *KeeperTestSuite) TestAddDisputeRoundFromBondRecordsCollectedAmount() {
	msg := s.TestSetNewDispute()
	sender := sdk.MustAccAddressFromBech32(msg.Creator)
	dispute, err := s.disputeKeeper.Disputes.Get(s.ctx, 1)
	s.NoError(err)

	dispute.DisputeStatus = types.Unresolved
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))

	roundFee := math.NewInt(1000)
	collected := math.NewInt(999)
	msg.PayFromBond = true
	s.reporterKeeper.On("FeeFromReporterStakeActual", s.ctx, sender, roundFee, dispute.HashId, false).Return(collected, nil)
	s.reporterKeeper.On("TotalReporterPower", s.ctx).Return(math.NewInt(1), nil)
	s.oracleKeeper.On("GetTotalTips", s.ctx).Return(math.NewInt(1), nil)
	s.NoError(s.disputeKeeper.AddDisputeRound(s.ctx, sender, dispute, msg))

	round, err := s.disputeKeeper.Disputes.Get(s.ctx, 2)
	s.NoError(err)
	s.Equal(dispute.BurnAmount.Add(collected), round.BurnAmount)
	s.Equal(dispute.FeeTotal.Add(collected), round.FeeTotal)
	s.Equal(types.Voting, round.DisputeStatus)
	s.reporterKeeper.AssertNotCalled(s.T(), "FeefromReporterStake", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func (s *KeeperTestSuite) TestSetBlockInfo() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	dispute := s.dispute(s.ctx)
	s.reporterKeeper.On("TotalReporterPower", s.ctx).Return(math.NewInt(1), nil)
	s.oracleKeeper.On("GetTotalTips", s.ctx).Return(math.NewInt(1), nil)
	s.NoError(s.disputeKeeper.SetBlockInfo(s.ctx, dispute.HashId))

	expectedBlockInfo := types.BlockInfo{
		TotalReporterPower: math.NewInt(1),
		TotalUserTips:      math.NewInt(1),
	}
	blockInfo, err := s.disputeKeeper.BlockInfo.Get(s.ctx, dispute.HashId)
	s.NoError(err)
	s.Equal(expectedBlockInfo, blockInfo)
}

func (s *KeeperTestSuite) TestCloseDispute() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	dispute := s.dispute(s.ctx)
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	open, err := s.disputeKeeper.GetOpenDisputes(s.ctx)
	s.NoError(err)
	s.Len(open, 1)

	s.NoError(s.disputeKeeper.CloseDispute(s.ctx, dispute.DisputeId))
	open, err = s.disputeKeeper.GetOpenDisputes(s.ctx)
	s.NoError(err)
	s.Len(open, 0)

	dispute, err = s.disputeKeeper.Disputes.Get(s.ctx, dispute.DisputeId)
	s.NoError(err)
	s.False(dispute.Open)
}

func (s *KeeperTestSuite) TestHasUnclaimedStakeFee() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	payer := sample.AccAddressBytes()
	dispute := s.dispute(s.ctx)
	report := dispute.InitialEvidence
	payerKey := collections.Join(dispute.DisputeId, payer.Bytes())
	unclaimed := func(addr sdk.AccAddress) bool {
		found, err := s.disputeKeeper.HasUnclaimedStakeFee(s.ctx, report, types.Warning, addr)
		s.NoError(err)
		return found
	}

	// no dispute on the report yet
	s.False(unclaimed(payer))

	// a from-stake fee on a dispute still waiting for payment does not count
	dispute.DisputeStatus = types.Prevote
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	s.NoError(s.disputeKeeper.DisputeFeePayer.Set(s.ctx, payerKey, types.PayerInfo{Amount: math.NewInt(10_000), FromBond: true}))
	s.False(unclaimed(payer))

	// once that dispute expires unpaid, the fee counts as unclaimed
	dispute.DisputeStatus = types.Failed
	dispute.Open = false
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	s.True(unclaimed(payer))

	// it only counts for the payer who made it
	s.False(unclaimed(sample.AccAddressBytes()))

	// a fee paid from a normal balance does not count
	s.NoError(s.disputeKeeper.DisputeFeePayer.Set(s.ctx, payerKey, types.PayerInfo{Amount: math.NewInt(10_000), FromBond: false}))
	s.False(unclaimed(payer))

	// claiming the refund removes the entry, so nothing is left
	s.NoError(s.disputeKeeper.DisputeFeePayer.Set(s.ctx, payerKey, types.PayerInfo{Amount: math.NewInt(10_000), FromBond: true}))
	s.True(unclaimed(payer))
	s.NoError(s.disputeKeeper.DisputeFeePayer.Remove(s.ctx, payerKey))
	s.False(unclaimed(payer))
}
