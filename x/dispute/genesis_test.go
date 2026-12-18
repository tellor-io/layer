package dispute_test

import (
	"bytes"
	"encoding/base64"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	keepertest "github.com/tellor-io/layer/testutil/keeper"
	"github.com/tellor-io/layer/testutil/nullify"
	"github.com/tellor-io/layer/x/dispute"
	"github.com/tellor-io/layer/x/dispute/keeper"
	"github.com/tellor-io/layer/x/dispute/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
)

func TestGenesis(t *testing.T) {
	genesisState := types.GenesisState{
		Params:                          types.DefaultParams(),
		Disputes:                        []*types.DisputeStateEntry{},
		Votes:                           []*types.VotesStateEntry{},
		Voter:                           []*types.VoterStateEntry{},
		ReportersWithDelegatorsWhoVoted: []*types.ReportersWithDelegatorsWhoVotedStateEntry{},
		BlockInfo:                       []*types.BlockInfoStateEntry{},
		DisputeFeePayer:                 []*types.DisputeFeePayerStateEntry{},
		Dust:                            math.ZeroInt(),
		VoteCountsByGroup:               []*types.VoteCountsByGroupStateEntry{},
		// this line is used by starport scaffolding # genesis/test/state
	}

	k, _, _, _, _, ctx := keepertest.DisputeKeeper(t)
	require.NotPanics(t, func() { dispute.InitGenesis(ctx, k, genesisState) })
	got := dispute.ExportGenesis(ctx, k)
	require.NotNil(t, got)

	nullify.Fill(&genesisState)
	nullify.Fill(got)

	genesisState.Params.TeamAddress = []byte("test team address")
	genesisState.Disputes = append(genesisState.Disputes, &types.DisputeStateEntry{DisputeId: 1, Dispute: &types.Dispute{DisputeId: 1}})
	genesisState.Votes = append(genesisState.Votes, &types.VotesStateEntry{DisputeId: 1, Vote: &types.Vote{Id: 1, VoteStart: time.Now()}})
	genesisState.ReportersWithDelegatorsWhoVoted = append(genesisState.ReportersWithDelegatorsWhoVoted, &types.ReportersWithDelegatorsWhoVotedStateEntry{ReporterAddress: []byte("reporter"), VotedAmount: math.NewInt(1_000_000)})
	genesisState.BlockInfo = append(genesisState.BlockInfo, &types.BlockInfoStateEntry{HashId: []byte("hash id"), BlockInfo: &types.BlockInfo{TotalReporterPower: math.NewInt(5_000_000), TotalUserTips: math.NewInt(10_000)}})
	genesisState.DisputeFeePayer = append(genesisState.DisputeFeePayer, &types.DisputeFeePayerStateEntry{DisputeId: 1, Payer: []byte("payer"), PayerInfo: &types.PayerInfo{Amount: math.NewInt(10_000), FromBond: false}})
	genesisState.Dust = math.NewInt(1000)
	genesisState.VoteCountsByGroup = append(genesisState.VoteCountsByGroup, &types.VoteCountsByGroupStateEntry{DisputeId: 1, Users: &types.VoteCounts{Support: 10, Against: 10, Invalid: 10}, Reporters: &types.VoteCounts{Support: 10, Against: 10, Invalid: 10}, Team: &types.VoteCounts{Support: 10, Against: 10, Invalid: 10}})

	k, _, _, _, _, ctx = keepertest.DisputeKeeper(t)
	require.NotPanics(t, func() { dispute.InitGenesis(ctx, k, genesisState) })
	got = dispute.ExportGenesis(ctx, k)
	require.NotNil(t, got)

	nullify.Fill(&genesisState)
	nullify.Fill(got)

	require.Equal(t, genesisState.Params, got.Params)
	require.Equal(t, genesisState.Disputes, got.Disputes)
	require.Equal(t, genesisState.Votes, got.Votes)
	require.Equal(t, genesisState.ReportersWithDelegatorsWhoVoted, got.ReportersWithDelegatorsWhoVoted)
	require.Equal(t, genesisState.BlockInfo, got.BlockInfo)
	require.Equal(t, genesisState.DisputeFeePayer, got.DisputeFeePayer)
	require.Equal(t, genesisState.Dust, got.Dust)
	require.Equal(t, genesisState.VoteCountsByGroup, got.VoteCountsByGroup)
	// Clean up the exported state file
	err := os.Remove("dispute_module_state.json")
	require.NoError(t, err)

	// this line is used by starport scaffolding # genesis/test/assert
}

func TestPayerLimitGenesis(t *testing.T) {
	k, _, _, _, _, ctx := keepertest.DisputeKeeper(t)
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	am := dispute.NewAppModule(cdc, k, nil, nil)
	// A genesis produced before the limit existed has no corresponding JSON field.
	legacy := []byte(`{"params":{"team_address":"dGVhbQ=="}}`)
	require.NoError(t, am.ValidateGenesis(cdc, nil, legacy))
	am.InitGenesis(ctx, cdc, legacy)
	params, err := k.Params.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, []byte("team"), params.TeamAddress)
	require.Equal(t, types.DefaultMaxRoundOnePayers, params.MaxRoundOnePayers)
	require.Error(t, am.ValidateGenesis(cdc, nil, []byte(`{"params":{"max_round_one_payers":"0"}}`)))
	require.Error(t, am.ValidateGenesis(cdc, nil, []byte(`{"params":{"max_round_one_payers":"1"}}`)))
	require.Error(t, am.ValidateGenesis(cdc, nil, []byte(`{"disputes":[{"dispute_id":"1","dispute":{"max_round_one_payers":"1"}}]}`)))
}

func TestGenesisPerRoundBlockInfo(t *testing.T) {
	defer func() {
		_ = os.Remove("dispute_module_state.json")
	}()

	k, _, _, _, _, ctx := keepertest.DisputeKeeper(t)
	ctx = ctx.WithBlockHeight(500)
	shared := []byte("shared-round-hash")
	legacyHash := []byte("legacy-round-hash")
	liveHash := []byte("live-round-hash")
	info1 := types.BlockInfo{TotalReporterPower: math.NewInt(11), TotalUserTips: math.NewInt(22)}
	info2 := types.BlockInfo{TotalReporterPower: math.NewInt(33), TotalUserTips: math.NewInt(44)}
	legacyInfo := types.BlockInfo{TotalReporterPower: math.NewInt(55), TotalUserTips: math.NewInt(66)}
	liveInfo := types.BlockInfo{TotalReporterPower: math.NewInt(77), TotalUserTips: math.NewInt(88)}

	open := func(id, round, block uint64, hash []byte) types.Dispute {
		return types.Dispute{
			DisputeId:      id,
			HashId:         hash,
			DisputeRound:   round,
			BlockNumber:    block,
			DisputeStatus:  types.Voting,
			Open:           true,
			DisputeEndTime: time.Now().Add(time.Hour),
		}
	}
	d1 := open(1, 1, 10, shared)
	d2 := open(2, 2, 20, shared)
	d3 := open(3, 2, 30, legacyHash)
	d4 := open(4, 2, 500, liveHash)
	for _, d := range []types.Dispute{d1, d2, d3, d4} {
		require.NoError(t, k.Disputes.Set(ctx, d.DisputeId, d))
	}
	require.NoError(t, k.BlockInfo.Set(ctx, keeper.DisputeBlockInfoKey(1), info1))
	require.NoError(t, k.BlockInfo.Set(ctx, keeper.DisputeBlockInfoKey(2), info2))
	require.NoError(t, k.BlockInfo.Set(ctx, legacyHash, legacyInfo))
	require.NoError(t, k.BlockInfo.Set(ctx, liveHash, liveInfo))
	require.NoError(t, k.VoteCountsByGroup.Set(ctx, 1, types.StakeholderVoteCounts{
		Users: types.VoteCounts{Support: 1},
	}))
	require.NoError(t, k.VoteCountsByGroup.Set(ctx, 4, types.StakeholderVoteCounts{
		Users: types.VoteCounts{Support: 4},
	}))

	var got *types.GenesisState
	require.NotPanics(t, func() { got = dispute.ExportGenesis(ctx, k) })
	require.Len(t, got.Disputes, 4)
	require.Len(t, got.BlockInfo, 3)
	require.Equal(t, info1, *blockInfoByKey(t, got.BlockInfo, keeper.DisputeBlockInfoKey(1)))
	require.Equal(t, info2, *blockInfoByKey(t, got.BlockInfo, keeper.DisputeBlockInfoKey(2)))
	require.Equal(t, legacyInfo, *blockInfoByKey(t, got.BlockInfo, legacyHash))
	require.Nil(t, findBlockInfo(got.BlockInfo, shared))
	require.Nil(t, findBlockInfo(got.BlockInfo, liveHash))
	require.Nil(t, findBlockInfo(got.BlockInfo, keeper.DisputeBlockInfoKey(4)))
	require.Len(t, got.VoteCountsByGroup, 2)
	gotCounts := map[uint64]uint64{}
	for _, entry := range got.VoteCountsByGroup {
		gotCounts[entry.DisputeId] = entry.Users.Support
	}
	require.Equal(t, map[uint64]uint64{1: 1, 4: 4}, gotCounts)

	raw, err := os.ReadFile("dispute_module_state.json")
	require.NoError(t, err)
	for _, entry := range got.BlockInfo {
		require.Contains(t, string(raw), base64.StdEncoding.EncodeToString(entry.HashId))
	}

	k2, _, _, _, _, ctx2 := keepertest.DisputeKeeper(t)
	require.NotPanics(t, func() { dispute.InitGenesis(ctx2, k2, *got) })
	for _, tc := range []struct {
		id   uint64
		want types.BlockInfo
	}{
		{1, info1},
		{2, info2},
		{3, legacyInfo},
	} {
		dispute, err := k2.Disputes.Get(ctx2, tc.id)
		require.NoError(t, err)
		gotInfo, err := k2.GetBlockInfo(ctx2, dispute)
		require.NoError(t, err)
		require.Equal(t, tc.want, gotInfo)
	}
	importedLive, err := k2.Disputes.Get(ctx2, 4)
	require.NoError(t, err)
	_, err = k2.GetBlockInfo(ctx2, importedLive)
	require.ErrorIs(t, err, collections.ErrNotFound)
	hasLive, err := k2.BlockInfo.Has(ctx2, liveHash)
	require.NoError(t, err)
	require.False(t, hasLive)
}

func findBlockInfo(entries []*types.BlockInfoStateEntry, key []byte) *types.BlockInfo {
	for _, entry := range entries {
		if entry != nil && bytes.Equal(entry.HashId, key) {
			return entry.BlockInfo
		}
	}
	return nil
}

func blockInfoByKey(t *testing.T, entries []*types.BlockInfoStateEntry, key []byte) *types.BlockInfo {
	t.Helper()
	info := findBlockInfo(entries, key)
	require.NotNil(t, info)
	return info
}
