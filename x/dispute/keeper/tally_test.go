package keeper_test

import (
	"errors"
	"fmt"
	"time"

	"github.com/tellor-io/layer/testutil/sample"
	layertypes "github.com/tellor-io/layer/types"
	disputekeeper "github.com/tellor-io/layer/x/dispute/keeper"
	"github.com/tellor-io/layer/x/dispute/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

func (s *KeeperTestSuite) TestGetVotersExist() {
	require := s.Require()
	ctx := s.ctx
	require.NotNil(ctx)
	k := s.disputeKeeper
	require.NotNil(k)

	voter := sample.AccAddressBytes()
	require.NoError(k.Voter.Set(ctx, collections.Join(uint64(1), voter.Bytes()), types.Voter{
		Vote:          1,
		VoterPower:    math.NewInt(100),
		ReporterPower: math.NewInt(100),
		RewardClaimed: false,
	}))

	// 1 voter
	_, err := k.GetVotersExist(ctx, 1)
	require.NoError(err)
}

// func (s *KeeperTestSuite) TestGetVoters() {
// 	require := s.Require()
// 	ctx := s.ctx
// 	k := s.disputeKeeper
// 	require.NotNil(k)
// 	require.NotNil(ctx)

// 	res, err := s.disputeKeeper.GetVotersExist(ctx, 1)
// 	require.Empty(res)
// 	require.NoError(err)

// 	voter := sample.AccAddressBytes()
// 	require.NoError(k.Voter.Set(ctx, collections.Join(uint64(1), voter.Bytes()), types.Voter{Vote: types.VoteEnum_VOTE_SUPPORT, VoterPower: math.OneInt()}))

// 	res, err = s.disputeKeeper.GetVotersExist(ctx, 1)
// 	require.NoError(err)
// 	require.Equal(res[0].Value.Vote, types.VoteEnum_VOTE_SUPPORT)
// 	require.Equal(res[0].Value.VoterPower, math.OneInt())

// 	voter2 := sample.AccAddressBytes()
// 	require.NoError(k.Voter.Set(ctx, collections.Join(uint64(1), voter2.Bytes()), types.Voter{Vote: types.VoteEnum_VOTE_SUPPORT, VoterPower: math.OneInt()}))

// 	res, err = s.disputeKeeper.GetVotersExist(ctx, 1)
// 	require.NoError(err)
// 	require.Equal(res[0].Value.Vote, types.VoteEnum_VOTE_SUPPORT)
// 	require.Equal(res[0].Value.VoterPower, math.OneInt())
// 	require.Equal(res[1].Value.Vote, types.VoteEnum_VOTE_SUPPORT)
// 	require.Equal(res[1].Value.VoterPower, math.OneInt())
// }

func (s *KeeperTestSuite) TestGetAccountBalance() {
	require := s.Require()
	ctx := s.ctx
	k := s.disputeKeeper
	require.NotNil(k)
	require.NotNil(ctx)

	addr := sample.AccAddressBytes()
	s.bankKeeper.On("GetBalance", ctx, addr, layertypes.BondDenom).Return(sdk.NewCoin(layertypes.BondDenom, math.NewInt(100)), nil)

	balance, err := k.GetAccountBalance(ctx, addr)
	require.NoError(err)
	require.Equal(balance, math.NewInt(100))
}

func (s *KeeperTestSuite) TestRatio() {
	require := s.Require()

	// 11/33 --> 11111111
	ratio := disputekeeper.Ratio(math.LegacyNewDec(33), math.LegacyNewDec(11))
	expected := math.LegacyNewDec(1).Quo(math.LegacyNewDec(9)).Mul(math.LegacyNewDec(1e8)) // 6 for power reduction, 2 for using tens place numbers
	fmt.Println(ratio)
	require.Equal(ratio.TruncateDec(), expected.TruncateDec()) // not sure of a better way to compare...
	// 25/25 --> 25/100
	ratio = disputekeeper.Ratio(math.LegacyNewDec(33), math.LegacyNewDec(33))
	expected = math.LegacyNewDec(3).Quo(math.LegacyNewDec(9)).Mul(math.LegacyNewDec(1e8))
	require.Equal(ratio.TruncateDec(), expected.TruncateDec())
	// 0/25 --> 0/100
	ratio = disputekeeper.Ratio(math.LegacyNewDec(33), math.LegacyNewDec(0))
	fmt.Println(ratio)
	require.Equal(ratio, math.LegacyNewDec(0))
	// 25/0 --> 100/0
	ratio = disputekeeper.Ratio(math.LegacyNewDec(0), math.LegacyNewDec(33))
	fmt.Println(ratio)
	require.Equal(ratio, math.LegacyNewDec(0))

	// big numbers
	// ex. total reporter power is 1_000_000 trb, all of them have voted
	ratio = disputekeeper.Ratio(math.LegacyNewDec(1_000_000), math.LegacyNewDec(1_000_000))
	expected = math.LegacyNewDec(3).Quo(math.LegacyNewDec(9)).Mul(math.LegacyNewDec(1e8))
	fmt.Println(ratio)
	require.Equal(ratio.TruncateDec(), expected.TruncateDec())

	// ex. total reporter power is 1e14 trb, 1e13 trb have voted
	ratio = disputekeeper.Ratio(math.LegacyNewDec(1e14), math.LegacyNewDec(1e13))
	expected = math.LegacyNewDec(1e13).Quo(math.LegacyNewDec(3e14)).Mul(math.LegacyNewDec(1e8))
	fmt.Println(ratio)
	require.Equal(ratio.TruncateDec(), expected.TruncateDec())
}

func (s *KeeperTestSuite) TestTallyVote() {
	k := s.disputeKeeper
	bk := s.bankKeeper
	ctx := s.ctx
	require := s.Require()
	require.NotNil(k)
	require.NotNil(ctx)

	testCases := []struct {
		name          string
		disputeId     uint64
		setup         func()
		teardown      func()
		expectedError error
		expectedVotes types.StakeholderVoteCounts
	}{
		{
			name:      "vote already tallied",
			disputeId: uint64(1),
			setup: func() {
				disputeId := uint64(1)
				require.NoError(k.Votes.Set(ctx, uint64(1), types.Vote{
					Id:         disputeId,
					VoteResult: types.VoteResult_INVALID,
				}))
			},
			teardown: func() {
				disputeId := uint64(1)
				require.NoError(k.Votes.Remove(ctx, disputeId))
			},
			expectedError: errors.New("vote already tallied"),
		},
		{
			name:      "team votes only",
			disputeId: uint64(2),
			setup: func() {
				disputeId := uint64(2)
				// get team address
				teamAddr, err := k.GetTeamAddress(ctx)
				require.NoError(err)
				// set dispute voting status
				require.NoError(k.Votes.Set(ctx, disputeId, types.Vote{
					Id:         disputeId,
					VoteResult: types.VoteResult_NO_TALLY,
				}))
				// set dispute info
				require.NoError(k.Disputes.Set(ctx, disputeId, types.Dispute{
					HashId:    []byte("hashId2"),
					DisputeId: disputeId,
				}))
				// set block info
				require.NoError(k.BlockInfo.Set(ctx, []byte("hashId2"), types.BlockInfo{
					TotalReporterPower: math.NewInt(50 * 1e6),
					TotalUserTips:      math.NewInt(50 * 1e6),
				}))
				// set vote counts by group
				require.NoError(k.VoteCountsByGroup.Set(ctx, disputeId, types.StakeholderVoteCounts{
					Team: types.VoteCounts{Support: 0, Against: 0, Invalid: 0},
				}))
				// set team vote
				require.NoError(k.Voter.Set(ctx, collections.Join(disputeId, teamAddr.Bytes()), types.Voter{Vote: types.VoteEnum_VOTE_SUPPORT, VoterPower: math.NewInt(33333333)}))
				// mock for GetTotalSupply
				bk.On("GetSupply", ctx, layertypes.BondDenom).Return(sdk.Coin{Denom: layertypes.BondDenom, Amount: math.NewInt(250 * 1e6)}, nil)
			},
			teardown:      func() {},
			expectedError: errors.New("vote period not ended and quorum not reached"),
			expectedVotes: types.StakeholderVoteCounts{
				Team:      types.VoteCounts{Support: 33333333, Against: 0, Invalid: 0},
				Reporters: types.VoteCounts{Support: 0, Against: 0, Invalid: 0},
				Users:     types.VoteCounts{Support: 0, Against: 0, Invalid: 0},
			},
		},
		{
			name:      "team votes, some users vote, quorum not reached",
			disputeId: uint64(2),
			setup: func() {
				disputeId := uint64(2)
				require.NoError(k.VoteCountsByGroup.Set(ctx, disputeId, types.StakeholderVoteCounts{
					Team:      types.VoteCounts{Support: 33333333, Against: 0, Invalid: 0},
					Users:     types.VoteCounts{Support: 10000000, Against: 0, Invalid: 0},
					Reporters: types.VoteCounts{Support: 0, Against: 0, Invalid: 0},
				}))
			},
			teardown:      func() {},
			expectedError: errors.New("vote period not ended and quorum not reached"),
			expectedVotes: types.StakeholderVoteCounts{
				Team:      types.VoteCounts{Support: 33333333, Against: 0, Invalid: 0},
				Reporters: types.VoteCounts{Support: 0, Against: 0, Invalid: 0},
				Users:     types.VoteCounts{Support: 10000000, Against: 0, Invalid: 0},
			},
		},
		{
			name:      "team votes, all users vote, reporters vote, quorum reached but not in agreement and voting is still open",
			disputeId: uint64(2),
			setup: func() {
				disputeId := uint64(2)
				require.NoError(k.Disputes.Set(ctx, disputeId, types.Dispute{
					HashId:    []byte("hashId4"),
					DisputeId: disputeId,
					Open:      true,
				}))
				require.NoError(k.BlockInfo.Set(ctx, []byte("hashId4"), types.BlockInfo{
					TotalReporterPower: math.NewInt(60 * 1e6),
					TotalUserTips:      math.NewInt(60 * 1e6),
				}))
				require.NoError(k.VoteCountsByGroup.Set(ctx, disputeId, types.StakeholderVoteCounts{
					Team:      types.VoteCounts{Support: 33333333, Against: 0, Invalid: 0},
					Users:     types.VoteCounts{Support: 0, Against: 20 * 1e6, Invalid: 0},
					Reporters: types.VoteCounts{Support: 0, Against: 20 * 1e6, Invalid: 0},
				}))
			},
			teardown:      func() {},
			expectedError: errors.New(types.ErrNoQuorumStillVoting.Error()),
			expectedVotes: types.StakeholderVoteCounts{
				Team:      types.VoteCounts{Support: 33333333, Against: 0, Invalid: 0},
				Reporters: types.VoteCounts{Support: 0, Against: 20 * 1e6, Invalid: 0},
				Users:     types.VoteCounts{Support: 0, Against: 20 * 1e6, Invalid: 0},
			},
		},
		{
			name:      "everybody votes, quorum reached and dispute is closed",
			disputeId: uint64(4),
			setup: func() {
				disputeId := uint64(4)
				// get team address
				teamAddr, err := k.GetTeamAddress(ctx)
				require.NoError(err)
				// set dispute voting status
				require.NoError(k.Votes.Set(ctx, disputeId, types.Vote{
					Id:         disputeId,
					VoteResult: types.VoteResult_NO_TALLY,
				}))
				// set dispute info
				require.NoError(k.Disputes.Set(ctx, disputeId, types.Dispute{
					HashId:    []byte("hashId4"),
					DisputeId: disputeId,
				}))
				// set block info
				require.NoError(k.BlockInfo.Set(ctx, []byte("hashId4"), types.BlockInfo{
					TotalReporterPower: math.NewInt(60 * 1e6),
					TotalUserTips:      math.NewInt(60 * 1e6),
				}))
				// set vote counts by group
				require.NoError(k.VoteCountsByGroup.Set(ctx, disputeId, types.StakeholderVoteCounts{
					Team:      types.VoteCounts{Support: 0, Against: 0, Invalid: 33333333},
					Users:     types.VoteCounts{Support: 22500000, Against: 22500000, Invalid: 15000000},
					Reporters: types.VoteCounts{Support: 27500000, Against: 22500000, Invalid: 10000000},
				}))
				// set team vote
				require.NoError(k.Voter.Set(ctx, collections.Join(disputeId, teamAddr.Bytes()), types.Voter{Vote: types.VoteEnum_VOTE_INVALID, VoterPower: math.NewInt(25000000)}))
				// mock for GetTotalSupply
				bk.On("GetSupply", ctx, layertypes.BondDenom).Return(sdk.Coin{Denom: layertypes.BondDenom, Amount: math.NewInt(60 * 1e6)}, nil)
			},
			teardown:      func() {},
			expectedError: nil,
			expectedVotes: types.StakeholderVoteCounts{
				Team:      types.VoteCounts{Support: 0, Against: 0, Invalid: 33333333},
				Users:     types.VoteCounts{Support: 22500000, Against: 22500000, Invalid: 15000000},
				Reporters: types.VoteCounts{Support: 27500000, Against: 22500000, Invalid: 10000000},
			},
		},
		{
			name:      "51% ratio is reached but for a split vote and dispute is still in voting period",
			disputeId: uint64(6),
			setup: func() {
				disputeId := uint64(6)
				// get team address
				teamAddr, err := k.GetTeamAddress(ctx)
				require.NoError(err)
				// set dispute voting status
				require.NoError(k.Votes.Set(ctx, disputeId, types.Vote{
					Id:         disputeId,
					VoteResult: types.VoteResult_NO_TALLY,
				}))
				// set dispute info
				require.NoError(k.Disputes.Set(ctx, disputeId, types.Dispute{
					HashId:    []byte("hashId4"),
					DisputeId: disputeId,
					Open:      true,
				}))
				// set block info
				require.NoError(k.BlockInfo.Set(ctx, []byte("hashId4"), types.BlockInfo{
					TotalReporterPower: math.NewInt(60 * 1e6),
					TotalUserTips:      math.NewInt(60 * 1e6),
				}))
				// set vote counts by group
				require.NoError(k.VoteCountsByGroup.Set(ctx, disputeId, types.StakeholderVoteCounts{
					Team:      types.VoteCounts{Support: 0, Against: 0, Invalid: 33333333},
					Users:     types.VoteCounts{Support: 22500000, Against: 22500000, Invalid: 15000000},
					Reporters: types.VoteCounts{Support: 27500000, Against: 22500000, Invalid: 10000000},
				}))
				// set team vote
				require.NoError(k.Voter.Set(ctx, collections.Join(disputeId, teamAddr.Bytes()), types.Voter{Vote: types.VoteEnum_VOTE_INVALID, VoterPower: math.NewInt(25000000)}))
				// mock for GetTotalSupply
				bk.On("GetSupply", ctx, layertypes.BondDenom).Return(sdk.Coin{Denom: layertypes.BondDenom, Amount: math.NewInt(60 * 1e6)}, nil)
			},
			teardown:      func() {},
			expectedError: errors.New(types.ErrNoQuorumStillVoting.Error()),
			expectedVotes: types.StakeholderVoteCounts{
				Team:      types.VoteCounts{Support: 0, Against: 0, Invalid: 33333333},
				Users:     types.VoteCounts{Support: 22500000, Against: 22500000, Invalid: 15000000},
				Reporters: types.VoteCounts{Support: 27500000, Against: 22500000, Invalid: 10000000},
			},
		},
	}
	for _, tc := range testCases {
		if tc.setup != nil {
			fmt.Println(tc.name)
			s.Run(tc.name, tc.setup)
		}
		err := k.TallyVote(ctx, tc.disputeId)
		if tc.expectedError != nil {
			require.Error(err)
			fmt.Println("err: ", err)
			require.ErrorContains(err, tc.expectedError.Error())
		} else {
			require.NoError(err)
			votesByGroup, err := k.VoteCountsByGroup.Get(ctx, tc.disputeId)
			fmt.Println("votesByGroup: ", votesByGroup)
			require.NoError(err)
			require.Equal(tc.expectedVotes, votesByGroup)
			dispute, err := k.Disputes.Get(ctx, tc.disputeId)
			require.NoError(err)
			fmt.Println("dispute: ", dispute)
		}
		if tc.teardown != nil {
			s.Run(tc.name, tc.teardown)
		}
	}
}

func (s *KeeperTestSuite) TestTallyVoteZeroGroupDenominator() {
	testCases := []struct {
		name       string
		disputeID  uint64
		blockInfo  types.BlockInfo
		voteCounts types.StakeholderVoteCounts
		voter      types.Voter
	}{
		{
			name:      "user votes with zero total tips",
			disputeID: 100,
			blockInfo: types.BlockInfo{
				TotalReporterPower: math.NewInt(100),
				TotalUserTips:      math.ZeroInt(),
			},
			voteCounts: types.StakeholderVoteCounts{
				Users: types.VoteCounts{Support: 10},
			},
			voter: types.Voter{
				Vote:       types.VoteEnum_VOTE_SUPPORT,
				VoterPower: math.NewInt(10),
			},
		},
		{
			name:      "reporter votes with zero total reporter power",
			disputeID: 101,
			blockInfo: types.BlockInfo{
				TotalReporterPower: math.ZeroInt(),
				TotalUserTips:      math.NewInt(100),
			},
			voteCounts: types.StakeholderVoteCounts{
				Reporters: types.VoteCounts{Support: 10},
			},
			voter: types.Voter{
				Vote:          types.VoteEnum_VOTE_SUPPORT,
				ReporterPower: math.NewInt(10),
			},
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, func() {
			ctx := s.ctx.WithBlockTime(time.Now())
			hashID := []byte(fmt.Sprintf("zero-denominator-%d", tc.disputeID))
			voter := sample.AccAddressBytes()

			s.Require().NoError(s.disputeKeeper.Votes.Set(ctx, tc.disputeID, types.Vote{
				Id:         tc.disputeID,
				VoteEnd:    ctx.BlockTime().Add(-time.Second),
				VoteResult: types.VoteResult_NO_TALLY,
			}))
			s.Require().NoError(s.disputeKeeper.Disputes.Set(ctx, tc.disputeID, types.Dispute{
				HashId:         hashID,
				DisputeId:      tc.disputeID,
				DisputeStatus:  types.Voting,
				DisputeEndTime: ctx.BlockTime().Add(time.Hour),
				DisputeRound:   1,
				Open:           true,
			}))
			s.Require().NoError(s.disputeKeeper.BlockInfo.Set(ctx, hashID, tc.blockInfo))
			s.Require().NoError(s.disputeKeeper.VoteCountsByGroup.Set(ctx, tc.disputeID, tc.voteCounts))
			s.Require().NoError(s.disputeKeeper.Voter.Set(ctx, collections.Join(tc.disputeID, voter.Bytes()), tc.voter))

			s.Require().NoError(s.disputeKeeper.TallyVote(ctx, tc.disputeID))
			vote, err := s.disputeKeeper.Votes.Get(ctx, tc.disputeID)
			s.Require().NoError(err)
			s.Equal(types.VoteResult_NO_QUORUM_MAJORITY_INVALID, vote.VoteResult)
		})
	}
}

func (s *KeeperTestSuite) TestUpdateDispute() {
	k := s.disputeKeeper
	ctx := s.ctx
	require := s.Require()
	require.NotNil(k)
	require.NotNil(ctx)
	id := uint64(1)
	dispute := types.Dispute{
		HashId:          []byte("hashId"),
		DisputeId:       id,
		DisputeCategory: types.Minor,
	}

	// quorum support
	vote := types.Vote{
		Id:         id,
		VoteResult: types.VoteResult_SUPPORT,
	}
	scaledSupport := math.NewInt(100)
	scaledAgainst := math.ZeroInt()
	scaledInvalid := math.ZeroInt()

	require.NoError(k.UpdateDispute(ctx, id, dispute, vote, scaledSupport, scaledAgainst, scaledInvalid, true))
	disputeRes, err := k.Disputes.Get(ctx, id)
	require.NoError(err)
	require.Equal(disputeRes.DisputeId, dispute.DisputeId)
	require.Equal(disputeRes.HashId, dispute.HashId)
	require.Equal(disputeRes.DisputeCategory, dispute.DisputeCategory)
	voteRes, err := k.Votes.Get(ctx, id)
	require.NoError(err)
	require.Equal(voteRes.Id, vote.Id)
	require.Equal(voteRes.VoteResult, vote.VoteResult)

	// no quorum majority support
	vote = types.Vote{
		Id:         id,
		VoteResult: types.VoteResult_NO_QUORUM_MAJORITY_SUPPORT,
	}
	scaledSupport = math.NewInt(50)
	scaledAgainst = math.ZeroInt()
	scaledInvalid = math.ZeroInt()

	require.NoError(k.UpdateDispute(ctx, id, dispute, vote, scaledSupport, scaledAgainst, scaledInvalid, false))
	disputeRes, err = k.Disputes.Get(ctx, id)
	require.NoError(err)
	require.Equal(disputeRes.DisputeId, dispute.DisputeId)
	require.Equal(disputeRes.HashId, dispute.HashId)
	require.Equal(disputeRes.DisputeCategory, dispute.DisputeCategory)
	voteRes, err = k.Votes.Get(ctx, id)
	require.NoError(err)
	require.Equal(voteRes.Id, vote.Id)
	require.Equal(voteRes.VoteResult, vote.VoteResult)

	// quorum against
	vote = types.Vote{
		Id:         id,
		VoteResult: types.VoteResult_AGAINST,
	}
	scaledSupport = math.ZeroInt()
	scaledAgainst = math.NewInt(100)
	scaledInvalid = math.ZeroInt()

	require.NoError(k.UpdateDispute(ctx, id, dispute, vote, scaledSupport, scaledAgainst, scaledInvalid, true))
	disputeRes, err = k.Disputes.Get(ctx, id)
	require.NoError(err)
	require.Equal(disputeRes.DisputeId, dispute.DisputeId)
	require.Equal(disputeRes.HashId, dispute.HashId)
	require.Equal(disputeRes.DisputeCategory, dispute.DisputeCategory)
	voteRes, err = k.Votes.Get(ctx, id)
	require.NoError(err)
	require.Equal(voteRes.Id, vote.Id)
	require.Equal(voteRes.VoteResult, vote.VoteResult)

	// no quorum majority against
	vote = types.Vote{
		Id:         id,
		VoteResult: types.VoteResult_NO_QUORUM_MAJORITY_AGAINST,
	}
	scaledSupport = math.ZeroInt()
	scaledAgainst = math.NewInt(40)
	scaledInvalid = math.ZeroInt()

	require.NoError(k.UpdateDispute(ctx, id, dispute, vote, scaledSupport, scaledAgainst, scaledInvalid, false))
	disputeRes, err = k.Disputes.Get(ctx, id)
	require.NoError(err)
	require.Equal(disputeRes.DisputeId, dispute.DisputeId)
	require.Equal(disputeRes.HashId, dispute.HashId)
	require.Equal(disputeRes.DisputeCategory, dispute.DisputeCategory)
	voteRes, err = k.Votes.Get(ctx, id)
	require.NoError(err)
	require.Equal(voteRes.Id, vote.Id)
	require.Equal(voteRes.VoteResult, vote.VoteResult)

	// quorum invalid
	vote = types.Vote{
		Id:         id,
		VoteResult: types.VoteResult_INVALID,
	}
	scaledSupport = math.ZeroInt()
	scaledAgainst = math.ZeroInt()
	scaledInvalid = math.NewInt(51)

	require.NoError(k.UpdateDispute(ctx, id, dispute, vote, scaledSupport, scaledAgainst, scaledInvalid, true))
	disputeRes, err = k.Disputes.Get(ctx, id)
	require.NoError(err)
	require.Equal(disputeRes.DisputeId, dispute.DisputeId)
	require.Equal(disputeRes.HashId, dispute.HashId)
	require.Equal(disputeRes.DisputeCategory, dispute.DisputeCategory)
	voteRes, err = k.Votes.Get(ctx, id)
	require.NoError(err)
	require.Equal(voteRes.Id, vote.Id)
	require.Equal(voteRes.VoteResult, vote.VoteResult)

	// no quorum majority invalid
	vote = types.Vote{
		Id:         id,
		VoteResult: types.VoteResult_NO_QUORUM_MAJORITY_INVALID,
	}
	scaledSupport = math.ZeroInt()
	scaledAgainst = math.ZeroInt()
	scaledInvalid = math.NewInt(49)

	require.NoError(k.UpdateDispute(ctx, id, dispute, vote, scaledSupport, scaledAgainst, scaledInvalid, false))
	disputeRes, err = k.Disputes.Get(ctx, id)
	require.NoError(err)
	require.Equal(disputeRes.DisputeId, dispute.DisputeId)
	require.Equal(disputeRes.HashId, dispute.HashId)
	require.Equal(disputeRes.DisputeCategory, dispute.DisputeCategory)
	voteRes, err = k.Votes.Get(ctx, id)
	require.NoError(err)
	require.Equal(voteRes.Id, vote.Id)
	require.Equal(voteRes.VoteResult, vote.VoteResult)

	// tie with quorum - two options equal and highest (support == against)
	vote = types.Vote{
		Id:         id,
		VoteResult: types.VoteResult_NO_TALLY, // starts as NO_TALLY
	}
	scaledSupport = math.NewInt(50)
	scaledAgainst = math.NewInt(50)
	scaledInvalid = math.ZeroInt()

	require.NoError(k.UpdateDispute(ctx, id, dispute, vote, scaledSupport, scaledAgainst, scaledInvalid, true))
	voteRes, err = k.Votes.Get(ctx, id)
	require.NoError(err)
	require.Equal(types.VoteResult_INVALID, voteRes.VoteResult, "tie with quorum should result in INVALID")

	// tie without quorum - three-way tie
	vote = types.Vote{
		Id:         id,
		VoteResult: types.VoteResult_NO_TALLY,
	}
	scaledSupport = math.NewInt(33)
	scaledAgainst = math.NewInt(33)
	scaledInvalid = math.NewInt(33)

	require.NoError(k.UpdateDispute(ctx, id, dispute, vote, scaledSupport, scaledAgainst, scaledInvalid, false))
	voteRes, err = k.Votes.Get(ctx, id)
	require.NoError(err)
	require.Equal(types.VoteResult_NO_QUORUM_MAJORITY_INVALID, voteRes.VoteResult, "tie without quorum should result in NO_QUORUM_MAJORITY_INVALID")

	// tie: support == invalid, both higher than against
	vote = types.Vote{
		Id:         id,
		VoteResult: types.VoteResult_NO_TALLY,
	}
	scaledSupport = math.NewInt(40)
	scaledAgainst = math.NewInt(20)
	scaledInvalid = math.NewInt(40)

	require.NoError(k.UpdateDispute(ctx, id, dispute, vote, scaledSupport, scaledAgainst, scaledInvalid, true))
	voteRes, err = k.Votes.Get(ctx, id)
	require.NoError(err)
	require.Equal(types.VoteResult_INVALID, voteRes.VoteResult, "two-way tie with quorum should result in INVALID")
}

// TestTallyVoteUsesIdKeyedBlockInfo: a past round 2 has both snapshots. User votes
// of 10 against id-keyed tips of 10 fill the user group. The same votes against the
// hash-keyed tip total do not. Team plus a full user group reaches quorum and a
// 2_000_000 scaled support; team plus the hash ratio does not reach quorum.
func (s *KeeperTestSuite) TestTallyVoteUsesIdKeyedBlockInfo() {
	k := s.disputeKeeper
	ctx := s.ctx.WithBlockHeight(100).WithBlockTime(time.Now())
	const disputeID uint64 = 20
	hashID := []byte("tally-id-versus-hash")
	idInfo := types.BlockInfo{
		TotalReporterPower: math.NewInt(7),
		TotalUserTips:      math.NewInt(10),
	}
	hashInfo := types.BlockInfo{
		TotalReporterPower: math.NewInt(9_000_000),
		TotalUserTips:      math.NewInt(10_000_000),
	}
	dispute := types.Dispute{
		HashId:         hashID,
		DisputeId:      disputeID,
		DisputeStatus:  types.Voting,
		DisputeRound:   2,
		BlockNumber:    40,
		DisputeEndTime: ctx.BlockTime().Add(time.Hour),
		Open:           true,
	}
	s.Require().NoError(k.Disputes.Set(ctx, disputeID, dispute))
	s.Require().NoError(k.BlockInfo.Set(ctx, disputekeeper.DisputeBlockInfoKey(disputeID), idInfo))
	s.Require().NoError(k.BlockInfo.Set(ctx, hashID, hashInfo))
	s.seedTeamAndUserSupport(ctx, disputeID, 10)

	info, err := k.GetBlockInfo(ctx, dispute)
	s.Require().NoError(err)
	s.Equal(idInfo, info)
	userVotes := math.NewInt(10)
	scaledSupport := layertypes.PowerReduction.Add(userVotes.Mul(layertypes.PowerReduction).Quo(info.TotalUserTips))
	s.Equal(math.NewInt(2_000_000), scaledSupport)

	s.Require().NoError(k.TallyVote(ctx, disputeID))
	vote, err := k.Votes.Get(ctx, disputeID)
	s.Require().NoError(err)
	s.Equal(types.VoteResult_SUPPORT, vote.VoteResult)
	stored, err := k.Disputes.Get(ctx, disputeID)
	s.Require().NoError(err)
	s.Equal(types.Resolved, stored.DisputeStatus)
	s.True(stored.PendingExecution)
	s.False(stored.Open)
}

// TestTallyVoteLegacyRoundReadsHashSnapshot: an in-flight round 2 whose block is
// already in the past still has its snapshot only under the report hash.
func (s *KeeperTestSuite) TestTallyVoteLegacyRoundReadsHashSnapshot() {
	k := s.disputeKeeper
	ctx := s.ctx.WithBlockHeight(100).WithBlockTime(time.Now())
	const disputeID uint64 = 21
	hashID := []byte("legacy-round-hash")
	hashInfo := types.BlockInfo{
		TotalReporterPower: math.NewInt(20),
		TotalUserTips:      math.NewInt(10),
	}
	dispute := types.Dispute{
		HashId:         hashID,
		DisputeId:      disputeID,
		DisputeStatus:  types.Voting,
		DisputeRound:   2,
		BlockNumber:    40,
		DisputeEndTime: ctx.BlockTime().Add(time.Hour),
		Open:           true,
	}
	s.Require().NoError(k.Disputes.Set(ctx, disputeID, dispute))
	s.Require().NoError(k.BlockInfo.Set(ctx, hashID, hashInfo))
	hasIDKey, err := k.BlockInfo.Has(ctx, disputekeeper.DisputeBlockInfoKey(disputeID))
	s.Require().NoError(err)
	s.False(hasIDKey)
	s.seedTeamAndUserSupport(ctx, disputeID, 10)

	info, err := k.GetBlockInfo(ctx, dispute)
	s.Require().NoError(err)
	s.Equal(hashInfo, info)

	s.Require().NoError(k.TallyVote(ctx, disputeID))
	vote, err := k.Votes.Get(ctx, disputeID)
	s.Require().NoError(err)
	s.Equal(types.VoteResult_SUPPORT, vote.VoteResult)

	res, err := disputekeeper.NewQuerier(k).Tally(ctx, &types.QueryDisputesTallyRequest{DisputeId: disputeID})
	s.Require().NoError(err)
	s.Equal(uint64(10), res.Users.TotalGroupPower)
	s.Equal(uint64(20), res.Reporters.TotalGroupPower)
}

func (s *KeeperTestSuite) seedTeamAndUserSupport(ctx sdk.Context, disputeID uint64, userSupport uint64) {
	k := s.disputeKeeper
	teamAddr, err := k.GetTeamAddress(ctx)
	s.Require().NoError(err)
	s.Require().NoError(k.Votes.Set(ctx, disputeID, types.Vote{
		Id:         disputeID,
		VoteEnd:    ctx.BlockTime().Add(-time.Second),
		VoteResult: types.VoteResult_NO_TALLY,
	}))
	s.Require().NoError(k.VoteCountsByGroup.Set(ctx, disputeID, types.StakeholderVoteCounts{
		Users: types.VoteCounts{Support: userSupport},
	}))
	s.Require().NoError(k.Voter.Set(ctx, collections.Join(disputeID, teamAddr.Bytes()), types.Voter{
		Vote:          types.VoteEnum_VOTE_SUPPORT,
		VoterPower:    math.NewInt(1),
		ReporterPower: math.ZeroInt(),
	}))
}
