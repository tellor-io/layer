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
	s.reporterKeeper.On("EscrowReporterStake", s.ctx, reporterAcc, report.Power, uint64(1), math.NewInt(10000), backing, dispute.HashId).Return(nil)
	s.reporterKeeper.On("JailReporter", s.ctx, reporterAcc, uint64(0), report.BlockNumber, backing, dispute.HashId).Return(nil)
	s.oracleKeeper.On("FlagAggregateReport", s.ctx, report).Return(nil)
	s.NoError(s.disputeKeeper.SlashAndJailReporter(s.ctx, report, dispute.DisputeCategory, dispute.HashId))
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
	roundOneBlock := dispute.BlockNumber
	roundOneBlockInfo := types.BlockInfo{
		TotalReporterPower: math.NewInt(111),
		TotalUserTips:      math.NewInt(222),
	}
	s.NoError(s.disputeKeeper.BlockInfo.Set(s.ctx, dispute.HashId, roundOneBlockInfo))

	dispute.DisputeStatus = types.Unresolved
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, dispute.DisputeId, dispute))
	s.ctx = s.ctx.WithBlockHeight(s.ctx.BlockHeight() + 10).WithBlockTime(s.ctx.BlockTime().Add(time.Hour))
	roundTwoStartBlock := uint64(s.ctx.BlockHeight())

	s.bankKeeper.On("HasBalance", s.ctx, sender, msg.Fee).Return(true)
	s.bankKeeper.On("SendCoinsFromAccountToModule", s.ctx, sender, types.ModuleName, sdk.NewCoins(msg.Fee)).Return(nil)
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
	s.Equal(roundOneBlock, dispute1.BlockNumber)
	s.Equal(roundTwoStartBlock, dispute2.BlockNumber)
	s.Equal(roundTwoStartBlock, dispute2.DisputeStartBlock)

	// The round-1 snapshot stays on the hash key. Round 2 is not snapshotted
	// until EndBlocker, so it must not reuse round 1's totals in the opening block.
	blockInfo, err := s.disputeKeeper.BlockInfo.Get(s.ctx, dispute1.HashId)
	s.NoError(err)
	s.Equal(roundOneBlockInfo, blockInfo)
	_, err = s.disputeKeeper.GetBlockInfo(s.ctx, dispute2)
	s.ErrorIs(err, collections.ErrNotFound)
}

func (s *KeeperTestSuite) TestSetBlockInfo() {
	s.ctx = s.ctx.WithBlockTime(time.Now())
	dispute := s.dispute(s.ctx)
	s.reporterKeeper.On("TotalReporterPower", s.ctx).Return(math.NewInt(1), nil)
	s.oracleKeeper.On("GetTotalTips", s.ctx).Return(math.NewInt(1), nil)
	s.NoError(s.disputeKeeper.SetBlockInfo(s.ctx, dispute.DisputeId))

	expectedBlockInfo := types.BlockInfo{
		TotalReporterPower: math.NewInt(1),
		TotalUserTips:      math.NewInt(1),
	}
	blockInfo, err := s.disputeKeeper.GetBlockInfo(s.ctx, dispute)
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

func (s *KeeperTestSuite) TestCalculateRewardUsesEachRoundBlockNumber() {
	voter := sample.AccAddressBytes()
	// Past rounds freeze tips at their own heights. The final dispute's height is
	// 2000; a lookup there walks back to 80. Summing both rounds at 2000 yields
	// user power 160 and reward 160. The real heights yield 5+80 and reward 85.
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, 1, types.Dispute{
		DisputeId:   1,
		BlockNumber: 10,
	}))
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, 2, types.Dispute{
		DisputeId:   2,
		BlockNumber: 50,
	}))
	s.NoError(s.disputeKeeper.Disputes.Set(s.ctx, 3, types.Dispute{
		DisputeId:      3,
		BlockNumber:    2000,
		PrevDisputeIds: []uint64{1, 2},
		VoterReward:    math.NewInt(85),
	}))
	s.NoError(s.disputeKeeper.Votes.Set(s.ctx, 3, types.Vote{Id: 3, Executed: true}))
	for _, id := range []uint64{1, 2} {
		s.NoError(s.disputeKeeper.Voter.Set(s.ctx, collections.Join(id, voter.Bytes()), types.Voter{
			Vote:          types.VoteEnum_VOTE_SUPPORT,
			ReporterPower: math.ZeroInt(),
		}))
	}
	s.NoError(s.disputeKeeper.VoteCountsByGroup.Set(s.ctx, 1, types.StakeholderVoteCounts{
		Users: types.VoteCounts{Support: 5},
	}))
	s.NoError(s.disputeKeeper.VoteCountsByGroup.Set(s.ctx, 2, types.StakeholderVoteCounts{
		Users: types.VoteCounts{Support: 80},
	}))
	s.oracleKeeper.On("GetTipsAtBlockForTipper", s.ctx, uint64(10), voter).Return(math.NewInt(5), nil).Once()
	s.oracleKeeper.On("GetTipsAtBlockForTipper", s.ctx, uint64(50), voter).Return(math.NewInt(80), nil).Once()

	reward, err := s.disputeKeeper.CalculateReward(s.ctx, voter, 3)
	s.NoError(err)
	s.Equal(math.NewInt(85), reward)
	s.oracleKeeper.AssertExpectations(s.T())
}
