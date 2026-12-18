package keeper_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/tellor-io/layer/testutil/sample"
	"github.com/tellor-io/layer/x/reporter/keeper"
	"github.com/tellor-io/layer/x/reporter/mocks"
	"github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

const (
	// openSwitchBegan is inside the seeded open row. Canceling later keeps that
	// row, so a height before the cancel still sees the switch as unfinished.
	openSwitchBegan = uint64(40)
	olderSwitchDone = uint64(20)
)

func seedOpenSwitchWithOlderRow(t *testing.T, k keeper.Keeper, ctx sdk.Context, selector, openOriginal, olderOriginal []byte) {
	t.Helper()
	require.NoError(t, k.SelectorReporterSwitches.Set(ctx, selector, types.SelectorReporterSwitches{
		Switches: []types.SelectorReporterSwitch{
			{OriginalReporter: append([]byte(nil), openOriginal...), BeganHeight: openSwitchBegan, CompletedHeight: 0},
			{OriginalReporter: append([]byte(nil), olderOriginal...), BeganHeight: 10, CompletedHeight: olderSwitchDone},
		},
	}))
}

func requireOpenSwitchAborted(t *testing.T, k keeper.Keeper, ctx sdk.Context, selector, olderOriginal sdk.AccAddress) {
	t.Helper()
	history, err := k.SelectorReporterSwitches.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.Len(t, history.Switches, 2)
	require.Equal(t, openSwitchBegan, history.Switches[0].BeganHeight)
	require.Zero(t, history.Switches[0].CompletedHeight)
	require.Equal(t, uint64(ctx.BlockHeight()), history.Switches[0].CancelledHeight)
	require.Equal(t, olderOriginal.Bytes(), history.Switches[1].OriginalReporter)
	require.Equal(t, olderSwitchDone, history.Switches[1].CompletedHeight)
	require.Zero(t, history.Switches[1].CancelledHeight)
	unfinished, err := k.SelectorSwitchUnfinishedAt(ctx, selector, openSwitchBegan+10)
	require.NoError(t, err)
	require.True(t, unfinished)
	unfinished, err = k.SelectorSwitchUnfinishedAt(ctx, selector, uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.False(t, unfinished)
}

func mockSelectorBonded(sk *mocks.StakingKeeper, selector sdk.AccAddress) {
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet).Maybe()
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil).Maybe()
	val := stakingtypes.Validator{
		OperatorAddress: sdk.ValAddress(selector).String(),
		Status:          stakingtypes.Bonded,
		Tokens:          math.NewInt(1_000_000),
		DelegatorShares: math.LegacyNewDec(1_000),
	}
	sk.On("GetValidator", mock.Anything, sdk.ValAddress(selector)).Return(val, nil).Maybe()
	sk.On("IterateDelegatorDelegations", mock.Anything, selector, mock.AnythingOfType("func(types.Delegation) bool")).
		Return(nil).
		Run(func(args mock.Arguments) {
			fn := args.Get(2).(func(stakingtypes.Delegation) bool)
			fn(stakingtypes.Delegation{
				DelegatorAddress: selector.String(),
				ValidatorAddress: sdk.ValAddress(selector).String(),
				Shares:           math.LegacyNewDec(1000),
			})
		}).Maybe()
}

func TestFinalizePendingSwitchCleansOrphanWhenSelectorMissing(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)

	outgoing, incoming, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, outgoing.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, incoming.Bytes(), rep))

	outPK := collections.Join(outgoing.Bytes(), selector.Bytes())
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, outPK, types.PendingSwitchEntry{
		ToReporter:  incoming.Bytes(),
		UnlockBlock: 1,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(incoming.Bytes(), selector.Bytes()), outgoing.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, outgoing.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 1,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, incoming.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount:     1,
		IncomingMinUnlock: 1,
	}))
	older := sample.AccAddressBytes()
	seedOpenSwitchWithOlderRow(t, k, ctx, selector.Bytes(), outgoing.Bytes(), older.Bytes())

	_, err := k.ReporterStake(ctx, incoming, []byte{})
	require.NoError(t, err)

	hasOut, err := k.OutgoingPendingSwitches.Has(ctx, outPK)
	require.NoError(t, err)
	require.False(t, hasOut)

	hasIn, err := k.IncomingPendingSwitchIdx.Has(ctx, collections.Join(incoming.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, hasIn)

	_, err = k.ReporterPendingSwitchHeads.Get(ctx, outgoing.Bytes())
	require.ErrorIs(t, err, collections.ErrNotFound)
	_, err = k.ReporterPendingSwitchHeads.Get(ctx, incoming.Bytes())
	require.ErrorIs(t, err, collections.ErrNotFound)

	_, err = k.Selectors.Get(ctx, selector.Bytes())
	require.ErrorIs(t, err, collections.ErrNotFound, "missing selector must not be created on the abandoned target")
	requireOpenSwitchAborted(t, k, ctx, selector, older)
}

func TestGetReporterStakeFinalizesReadyPendingSwitches(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)

	outgoing, incoming, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, outgoing.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, incoming.Bytes(), rep))

	outPK := collections.Join(outgoing.Bytes(), selector.Bytes())
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, outPK, types.PendingSwitchEntry{
		ToReporter:  incoming.Bytes(),
		UnlockBlock: 1,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(incoming.Bytes(), selector.Bytes()), outgoing.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, outgoing.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 1,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, incoming.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount:     1,
		IncomingMinUnlock: 1,
	}))

	_, _, _, _, err := k.GetReporterStake(ctx, incoming)
	require.NoError(t, err)

	hasOut, err := k.OutgoingPendingSwitches.Has(ctx, outPK)
	require.NoError(t, err)
	require.False(t, hasOut)

	hasIn, err := k.IncomingPendingSwitchIdx.Has(ctx, collections.Join(incoming.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, hasIn)
}

func TestGetReporterStakeRejectsPendingSelfDemotion(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(10)

	reporter, target := sample.AccAddressBytes(), sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, reporter.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, target.Bytes(), rep))
	require.NoError(t, k.Selectors.Set(ctx, reporter.Bytes(), types.NewSelection(reporter, 1)))

	// Self-demotion pending but not yet unlocked — reporting must fail closed.
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(reporter.Bytes(), reporter.Bytes()), types.PendingSwitchEntry{
		ToReporter:  target.Bytes(),
		UnlockBlock: 100,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(target.Bytes(), reporter.Bytes()), reporter.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, reporter.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 100,
	}))

	_, _, _, _, err := k.GetReporterStake(ctx, reporter)
	require.ErrorIs(t, err, types.ErrReporterSelfDemoting)

	_, err = k.ReporterStake(ctx, reporter, []byte("qid"))
	require.ErrorIs(t, err, types.ErrReporterSelfDemoting)

	// Period data must not be rewritten by the failed stake path.
	_, err = k.ReporterPeriodData.Get(ctx, reporter)
	require.ErrorIs(t, err, collections.ErrNotFound)
}

func TestGetReporterStakeDoesNotFinalizeOwnReadySelfDemotion(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)

	reporter, target := sample.AccAddressBytes(), sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, reporter.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, target.Bytes(), rep))
	require.NoError(t, k.Selectors.Set(ctx, reporter.Bytes(), types.NewSelection(reporter, 1)))

	// Self-demotion is already past unlock — mutating stake on the demoter must fail
	// fast without applying (which would remove the row then not-found the Get).
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(reporter.Bytes(), reporter.Bytes()), types.PendingSwitchEntry{
		ToReporter:  target.Bytes(),
		UnlockBlock: 1,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(target.Bytes(), reporter.Bytes()), reporter.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, reporter.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 1,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount:     1,
		IncomingMinUnlock: 1,
	}))

	_, _, _, _, err := k.GetReporterStake(ctx, reporter)
	require.ErrorIs(t, err, types.ErrReporterSelfDemoting)

	_, err = k.ReporterStake(ctx, reporter, []byte("qid"))
	require.ErrorIs(t, err, types.ErrReporterSelfDemoting)

	has, err := k.Reporters.Has(ctx, reporter.Bytes())
	require.NoError(t, err)
	require.True(t, has, "demoter row must remain until the target mutates stake")

	hasOut, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(reporter.Bytes(), reporter.Bytes()))
	require.NoError(t, err)
	require.True(t, hasOut)
}

func TestFinalizePendingSwitchDropsWhenTargetSelfDemoting(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)

	source, demoting, dest, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, source.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, demoting.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, dest.Bytes(), rep))
	require.NoError(t, k.Selectors.Set(ctx, demoting.Bytes(), types.NewSelection(demoting, 1)))
	sel := types.NewSelection(source, 1)
	sel.SwitchOutLockedUntilBlock = 50
	require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), sel))

	// Selector scheduled source → demoting while demoting was healthy; unlock is ready.
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(source.Bytes(), selector.Bytes()), types.PendingSwitchEntry{
		ToReporter:  demoting.Bytes(),
		UnlockBlock: 50,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(demoting.Bytes(), selector.Bytes()), source.Bytes()))

	// Demoting reporter then scheduled self-demotion (not yet applied).
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(demoting.Bytes(), demoting.Bytes()), types.PendingSwitchEntry{
		ToReporter:  dest.Bytes(),
		UnlockBlock: 200,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(dest.Bytes(), demoting.Bytes()), demoting.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, source.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 50,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, demoting.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 200,
		IncomingCount:     1,
		IncomingMinUnlock: 50,
	}))
	older := sample.AccAddressBytes()
	seedOpenSwitchWithOlderRow(t, k, ctx, selector.Bytes(), source.Bytes(), older.Bytes())

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, mock.Anything, mock.Anything).Return(nil)

	_, err := k.ReporterStake(ctx, source, []byte{})
	require.NoError(t, err)

	selAfter, err := k.Selectors.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.True(t, bytes.Equal(selAfter.Reporter, source.Bytes()), "selection must stay on source, not land on demoting reporter")
	require.Equal(t, uint64(0), selAfter.SwitchOutLockedUntilBlock)

	hasOut, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(source.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, hasOut)
	hasIn, err := k.IncomingPendingSwitchIdx.Has(ctx, collections.Join(demoting.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, hasIn)

	hasDemoting, err := k.Reporters.Has(ctx, demoting.Bytes())
	require.NoError(t, err)
	require.True(t, hasDemoting)
	require.False(t, bytes.Equal(selAfter.Reporter, demoting.Bytes()))
	requireOpenSwitchAborted(t, k, ctx, selector, older)
}

func TestFinalizePendingSwitchClearsLockWhenTargetGone(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)

	source, selector, missing := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, source.Bytes(), rep))
	sel := types.NewSelection(source, 1)
	sel.SwitchOutLockedUntilBlock = 50
	require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), sel))

	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(source.Bytes(), selector.Bytes()), types.PendingSwitchEntry{
		ToReporter:  missing.Bytes(),
		UnlockBlock: 50,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(missing.Bytes(), selector.Bytes()), source.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, source.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 50,
	}))
	older := sample.AccAddressBytes()
	seedOpenSwitchWithOlderRow(t, k, ctx, selector.Bytes(), source.Bytes(), older.Bytes())

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, mock.Anything, mock.Anything).Return(nil)

	_, err := k.ReporterStake(ctx, source, []byte{})
	require.NoError(t, err)

	selAfter, err := k.Selectors.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.True(t, bytes.Equal(selAfter.Reporter, source.Bytes()))
	require.False(t, bytes.Equal(selAfter.Reporter, missing.Bytes()))
	require.Equal(t, uint64(0), selAfter.SwitchOutLockedUntilBlock)
	requireOpenSwitchAborted(t, k, ctx, selector, older)
}

func TestSelfDemotionCancelsIncomingPendingSwitches(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)

	demoting, target, source, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, demoting.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, target.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, source.Bytes(), rep))
	require.NoError(t, k.Selectors.Set(ctx, demoting.Bytes(), types.NewSelection(demoting, 1)))
	sel := types.NewSelection(source, 1)
	sel.SwitchOutLockedUntilBlock = 50
	require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), sel))
	require.NoError(t, k.ReporterPeriodData.Set(ctx, demoting, types.PeriodRewardData{
		Total:        math.ZeroInt(),
		RewardAmount: math.LegacyZeroDec(),
		Hash:         []byte("stale"),
	}))

	// Selector is mid-switch from source → demoting (not yet finalized).
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(source.Bytes(), selector.Bytes()), types.PendingSwitchEntry{
		ToReporter:  demoting.Bytes(),
		UnlockBlock: 50,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(demoting.Bytes(), selector.Bytes()), source.Bytes()))

	// Demoting reporter self-demotes to target (ready to finalize).
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(demoting.Bytes(), demoting.Bytes()), types.PendingSwitchEntry{
		ToReporter:  target.Bytes(),
		UnlockBlock: 1,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(target.Bytes(), demoting.Bytes()), demoting.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, demoting.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 1,
		IncomingCount:     1,
		IncomingMinUnlock: 50,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount:     1,
		IncomingMinUnlock: 1,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, source.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 50,
	}))
	older := sample.AccAddressBytes()
	prior := sample.AccAddressBytes()
	seedOpenSwitchWithOlderRow(t, k, ctx, selector.Bytes(), source.Bytes(), older.Bytes())
	// The demotion itself is open. An older completed row must survive the cancel of incoming switches.
	require.NoError(t, k.SelectorReporterSwitches.Set(ctx, demoting.Bytes(), types.SelectorReporterSwitches{
		Switches: []types.SelectorReporterSwitch{
			{OriginalReporter: demoting.Bytes(), BeganHeight: 30, CompletedHeight: 0},
			{OriginalReporter: prior.Bytes(), BeganHeight: 10, CompletedHeight: olderSwitchDone},
		},
	}))

	agent := sample.AccAddressBytes()
	require.NoError(t, k.TwoBitAgentToReporter.Set(ctx, agent.Bytes(), demoting.Bytes()))
	require.NoError(t, k.TwoBitReporterToAgent.Set(ctx, demoting.Bytes(), agent.Bytes()))
	pendingAgent := sample.AccAddressBytes()
	require.NoError(t, k.SetTwoBitReporter(ctx, demoting, pendingAgent))

	// After finalize, demoting becomes a selector of target — stake iteration needs staking mocks.
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	// Cancellation snapshots the outgoing reporter, so every selector is walked.
	sk.On("IterateDelegatorDelegations", mock.Anything, mock.Anything, mock.Anything).Return(nil)

	ctx = ctx.WithEventManager(sdk.NewEventManager())
	_, err := k.ReporterStake(ctx, target, []byte{})
	require.NoError(t, err)

	// Incoming join canceled: selector stays on source, lock cleared, pending gone.
	selAfter, err := k.Selectors.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.True(t, bytes.Equal(selAfter.Reporter, source.Bytes()))
	require.Equal(t, uint64(0), selAfter.SwitchOutLockedUntilBlock)

	hasOut, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(source.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, hasOut)
	hasIn, err := k.IncomingPendingSwitchIdx.Has(ctx, collections.Join(demoting.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, hasIn)

	hasDemoting, err := k.Reporters.Has(ctx, demoting.Bytes())
	require.NoError(t, err)
	require.False(t, hasDemoting)

	_, err = k.ReporterPeriodData.Get(ctx, demoting)
	require.ErrorIs(t, err, collections.ErrNotFound)

	hasAgent, err := k.TwoBitAgentToReporter.Has(ctx, agent.Bytes())
	require.NoError(t, err)
	require.False(t, hasAgent)
	hasTwoBit, err := k.TwoBitReporterToAgent.Has(ctx, demoting.Bytes())
	require.NoError(t, err)
	require.False(t, hasTwoBit)
	_, err = k.TwoBitPendingRequests.Get(ctx, demoting.Bytes())
	require.ErrorIs(t, err, collections.ErrNotFound)

	found := false
	for _, ev := range ctx.EventManager().Events() {
		if ev.Type != "pending_switch_canceled_self_demotion" {
			continue
		}
		attrs := map[string]string{}
		for _, a := range ev.Attributes {
			attrs[a.Key] = a.Value
		}
		require.Equal(t, selector.String(), attrs["selector"])
		require.Equal(t, source.String(), attrs["from_reporter"])
		require.Equal(t, demoting.String(), attrs["canceled_to_reporter"])
		require.Equal(t, "50", attrs["unlock_block"])
		found = true
	}
	require.True(t, found, "expected pending_switch_canceled_self_demotion event")

	require.False(t, bytes.Equal(selAfter.Reporter, demoting.Bytes()))
	requireOpenSwitchAborted(t, k, ctx, selector, older)

	demotingHistory, err := k.SelectorReporterSwitches.Get(ctx, demoting.Bytes())
	require.NoError(t, err)
	require.Len(t, demotingHistory.Switches, 2)
	require.Equal(t, demoting.Bytes(), demotingHistory.Switches[0].OriginalReporter)
	require.Equal(t, uint64(100), demotingHistory.Switches[0].CompletedHeight)
	require.Equal(t, prior.Bytes(), demotingHistory.Switches[1].OriginalReporter)
	require.Equal(t, olderSwitchDone, demotingHistory.Switches[1].CompletedHeight)
}

func TestFinalizePendingSwitchCancelsHistoryWhenSelectionReporterChanged(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)

	from, target, elsewhere, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	older := sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, from.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, target.Bytes(), rep))
	// Selection already points somewhere other than the pending switch's from reporter.
	require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), types.NewSelection(elsewhere, 1)))

	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(from.Bytes(), selector.Bytes()), types.PendingSwitchEntry{
		ToReporter:  target.Bytes(),
		UnlockBlock: 1,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(target.Bytes(), selector.Bytes()), from.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, from.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 1,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount:     1,
		IncomingMinUnlock: 1,
	}))
	seedOpenSwitchWithOlderRow(t, k, ctx, selector.Bytes(), from.Bytes(), older.Bytes())

	_, err := k.ReporterStake(ctx, from, []byte{})
	require.NoError(t, err)

	selAfter, err := k.Selectors.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.True(t, bytes.Equal(selAfter.Reporter, elsewhere.Bytes()))
	require.False(t, bytes.Equal(selAfter.Reporter, target.Bytes()))

	hasOut, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(from.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, hasOut)
	hasIn, err := k.IncomingPendingSwitchIdx.Has(ctx, collections.Join(target.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, hasIn)
	requireOpenSwitchAborted(t, k, ctx, selector, older)
}

func TestSwitchReporterScheduleAndFinalizeWritesHistory(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	scheduleHeight := int64(20)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(scheduleHeight)

	from, to, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, from.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, to.Bytes(), rep))
	require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), types.NewSelection(from, 1)))
	mockSelectorBonded(sk, selector)

	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{
		SelectorAddress: selector.String(),
		ReporterAddress: to.String(),
	})
	require.NoError(t, err)

	selPending, err := k.Selectors.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.True(t, bytes.Equal(selPending.Reporter, from.Bytes()))

	finalizeHeight := scheduleHeight + 1
	ctx = ctx.WithBlockHeight(finalizeHeight)
	_, err = k.ReporterStake(ctx, to, []byte{})
	require.NoError(t, err)

	history, err := k.SelectorReporterSwitches.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.Len(t, history.Switches, 1)
	require.Equal(t, from.Bytes(), history.Switches[0].OriginalReporter)
	require.Equal(t, uint64(scheduleHeight), history.Switches[0].BeganHeight)
	require.Equal(t, uint64(finalizeHeight), history.Switches[0].CompletedHeight)

	selFinal, err := k.Selectors.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.True(t, bytes.Equal(selFinal.Reporter, to.Bytes()))

	got, live, err := k.ReporterAtHeight(ctx, selector, uint64(scheduleHeight))
	require.NoError(t, err)
	require.False(t, live)
	require.True(t, bytes.Equal(got, from))

	got, live, err = k.ReporterAtHeight(ctx, selector, uint64(finalizeHeight))
	require.NoError(t, err)
	require.True(t, live)
	require.True(t, bytes.Equal(got, to))
}

func TestFinalizePendingSwitchWithoutHistoryLeavesNoRow(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)

	from, to, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, from.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, to.Bytes(), rep))
	require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), types.NewSelection(from, 1)))
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(from.Bytes(), selector.Bytes()), types.PendingSwitchEntry{
		ToReporter:  to.Bytes(),
		UnlockBlock: 1,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(to.Bytes(), selector.Bytes()), from.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, from.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 1,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, to.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount:     1,
		IncomingMinUnlock: 1,
	}))
	mockSelectorBonded(sk, selector)

	_, err := k.ReporterStake(ctx, to, []byte{})
	require.NoError(t, err)

	selAfter, err := k.Selectors.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.True(t, bytes.Equal(selAfter.Reporter, to.Bytes()))

	hasOut, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(from.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, hasOut)
	hasIn, err := k.IncomingPendingSwitchIdx.Has(ctx, collections.Join(to.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, hasIn)

	hasHistory, err := k.SelectorReporterSwitches.Has(ctx, selector.Bytes())
	require.NoError(t, err)
	require.False(t, hasHistory)
}

func TestNormalPendingSwitchKeepsTwoBitRegistration(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)

	outgoing, incoming, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	outgoingAgent, incomingAgent := sample.AccAddressBytes(), sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")
	require.NoError(t, k.Reporters.Set(ctx, outgoing.Bytes(), rep))
	require.NoError(t, k.Reporters.Set(ctx, incoming.Bytes(), rep))
	require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), types.NewSelection(outgoing.Bytes(), 1)))
	require.NoError(t, k.SetTwoBitMapping(ctx, outgoing.Bytes(), outgoingAgent.Bytes()))
	require.NoError(t, k.SetTwoBitMapping(ctx, incoming.Bytes(), incomingAgent.Bytes()))

	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(outgoing.Bytes(), selector.Bytes()), types.PendingSwitchEntry{
		ToReporter:  incoming.Bytes(),
		UnlockBlock: 1,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(incoming.Bytes(), selector.Bytes()), outgoing.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, outgoing.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 1,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, incoming.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount:     1,
		IncomingMinUnlock: 1,
	}))

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, mock.Anything, mock.Anything).Return(nil)

	_, err := k.ReporterStake(ctx, incoming, []byte("qid"))
	require.NoError(t, err)

	selAfter, err := k.Selectors.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.True(t, bytes.Equal(incoming.Bytes(), selAfter.Reporter))

	hasOutgoing, err := k.Reporters.Has(ctx, outgoing.Bytes())
	require.NoError(t, err)
	require.True(t, hasOutgoing)
	hasIncoming, err := k.Reporters.Has(ctx, incoming.Bytes())
	require.NoError(t, err)
	require.True(t, hasIncoming)

	got, err := k.TwoBitReporter(ctx, outgoingAgent)
	require.NoError(t, err)
	require.True(t, bytes.Equal(outgoing.Bytes(), got.Bytes()))
	got, err = k.TwoBitReporter(ctx, incomingAgent)
	require.NoError(t, err)
	require.True(t, bytes.Equal(incoming.Bytes(), got.Bytes()))

	stored, err := k.TwoBitReporterToAgent.Get(ctx, outgoing.Bytes())
	require.NoError(t, err)
	require.True(t, bytes.Equal(outgoingAgent.Bytes(), stored))
	stored, err = k.TwoBitReporterToAgent.Get(ctx, incoming.Bytes())
	require.NoError(t, err)
	require.True(t, bytes.Equal(incomingAgent.Bytes(), stored))
}

func setReporter(t *testing.T, k keeper.Keeper, ctx sdk.Context, addr sdk.AccAddress) {
	t.Helper()
	require.NoError(t, k.Reporters.Set(ctx, addr.Bytes(), types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r")))
}

func setOutgoingPending(t *testing.T, k keeper.Keeper, ctx sdk.Context, from, selector, to sdk.AccAddress, unlock uint64) {
	t.Helper()
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(from.Bytes(), selector.Bytes()), types.PendingSwitchEntry{
		ToReporter:  to.Bytes(),
		UnlockBlock: unlock,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(to.Bytes(), selector.Bytes()), from.Bytes()))
}

func TestDropPendingSwitchRestoresCurrentStake(t *testing.T) {
	t.Run("missing destination", func(t *testing.T) {
		k, sk, _, _, _, ms, ctx := setupMsgServer(t)
		now := time.Now().UTC().Truncate(time.Second)
		ctx = ctx.WithBlockTime(now).WithBlockHeight(10)
		from, to := sample.AccAddressBytes(), sample.AccAddressBytes()
		departing, stay, laterLocked := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
		setReporter(t, k, ctx, from)
		setReporter(t, k, ctx, to)
		require.NoError(t, k.Selectors.Set(ctx, stay.Bytes(), types.NewSelection(from, 1)))
		require.NoError(t, k.Selectors.Set(ctx, departing.Bytes(), types.NewSelection(from, 1)))
		require.NoError(t, k.Selectors.Set(ctx, laterLocked.Bytes(), types.NewSelection(from, 1)))
		require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, 1))

		stayAmt := math.NewInt(1_000_000)
		departAmt := math.NewInt(3_000_000)
		lockedAmt := math.NewInt(500_000)
		mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
			switch {
			case addr.Equals(stay):
				return stayAmt
			case addr.Equals(departing):
				return departAmt
			default:
				return lockedAmt
			}
		})

		_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{
			SelectorAddress: departing.String(),
			ReporterAddress: to.String(),
		})
		require.NoError(t, err)
		holdSwitchPending(t, k, ctx, from, departing, 1_000)
		excluded, err := k.GetDelegationsAmount(ctx, from.Bytes(), 10)
		require.NoError(t, err)
		require.True(t, excluded.Total.Equal(stayAmt.Add(lockedAmt)))
		require.Empty(t, originsFor(excluded, departing))

		stayAmt = math.NewInt(2_000_000)
		departAmt = math.NewInt(4_000_000)
		futureLock := now.Add(2 * time.Hour)
		lockedSel, err := k.Selectors.Get(ctx, laterLocked.Bytes())
		require.NoError(t, err)
		lockedSel.DisputeLockedUntil = futureLock
		require.NoError(t, k.Selectors.Set(ctx, laterLocked.Bytes(), lockedSel))
		require.NoError(t, k.Reporters.Remove(ctx, to))

		ctx = ctx.WithBlockHeight(1_001).WithBlockTime(now.Add(time.Minute))
		_, err = k.ReporterStake(ctx, from, nil)
		require.NoError(t, err)

		stillExcluded, err := k.GetDelegationsAmount(ctx, from.Bytes(), 10)
		require.NoError(t, err)
		require.True(t, stillExcluded.Total.Equal(math.NewInt(1_500_000)))
		require.Empty(t, originsFor(stillExcluded, departing))
		require.Equal(t, []uint64{1}, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 10))

		restored, err := k.GetDelegationsAmount(ctx, from.Bytes(), 1_001)
		require.NoError(t, err)
		require.True(t, restored.Total.Equal(math.NewInt(6_000_000)))
		require.True(t, originsFor(restored, stay)[0].Amount.Equal(math.NewInt(2_000_000)))
		require.True(t, originsFor(restored, departing)[0].Amount.Equal(math.NewInt(4_000_000)))
		require.Empty(t, originsFor(restored, laterLocked))
		require.Equal(t, []uint64{2}, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 1_001))

		sel, err := k.Selectors.Get(ctx, departing.Bytes())
		require.NoError(t, err)
		require.Equal(t, from.Bytes(), sel.Reporter)
		require.Zero(t, sel.SwitchOutLockedUntilBlock)
		has, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(from.Bytes(), departing.Bytes()))
		require.NoError(t, err)
		require.False(t, has)
		flagged, err := k.StakeRecalcFlag.Has(ctx, from.Bytes())
		require.NoError(t, err)
		require.False(t, flagged)
		recalcAt, err := k.RecalcAtTime.Get(ctx, from.Bytes())
		require.NoError(t, err)
		require.Equal(t, futureLock.Unix(), recalcAt)
	})

	t.Run("self-demoting destination", func(t *testing.T) {
		k, sk, _, _, _, ms, ctx := setupMsgServer(t)
		ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(10)
		from, to, elsewhere := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
		departing, stay := sample.AccAddressBytes(), sample.AccAddressBytes()
		setReporter(t, k, ctx, from)
		setReporter(t, k, ctx, to)
		setReporter(t, k, ctx, elsewhere)
		require.NoError(t, k.Selectors.Set(ctx, stay.Bytes(), types.NewSelection(from, 1)))
		require.NoError(t, k.Selectors.Set(ctx, departing.Bytes(), types.NewSelection(from, 1)))
		require.NoError(t, k.Selectors.Set(ctx, to.Bytes(), types.NewSelection(to, 1)))
		require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, 1))

		stayAmt := math.NewInt(1_000_000)
		departAmt := math.NewInt(3_000_000)
		mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
			if addr.Equals(stay) {
				return stayAmt
			}
			return departAmt
		})
		_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{
			SelectorAddress: departing.String(),
			ReporterAddress: to.String(),
		})
		require.NoError(t, err)
		setOutgoingPending(t, k, ctx, to, to, elsewhere, 9_000)
		head, err := k.ReporterPendingSwitchHeads.Get(ctx, to.Bytes())
		require.NoError(t, err)
		head.OutgoingCount = 1
		head.OutgoingMinUnlock = 9_000
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, to.Bytes(), head))

		stayAmt = math.NewInt(1_500_000)
		departAmt = math.NewInt(2_500_000)
		ctx = ctx.WithBlockHeight(11)
		_, err = k.ReporterStake(ctx, from, nil)
		require.NoError(t, err)

		restored, err := k.GetDelegationsAmount(ctx, from.Bytes(), 11)
		require.NoError(t, err)
		require.True(t, restored.Total.Equal(math.NewInt(4_000_000)))
		require.True(t, originsFor(restored, departing)[0].Amount.Equal(math.NewInt(2_500_000)))
		require.True(t, originsFor(restored, stay)[0].Amount.Equal(math.NewInt(1_500_000)))
		require.Equal(t, []uint64{2}, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 11))

		sel, err := k.Selectors.Get(ctx, departing.Bytes())
		require.NoError(t, err)
		require.Equal(t, from.Bytes(), sel.Reporter)
		hasTo, err := k.Reporters.Has(ctx, to.Bytes())
		require.NoError(t, err)
		require.True(t, hasTo)
		hasDemotion, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(to.Bytes(), to.Bytes()))
		require.NoError(t, err)
		require.True(t, hasDemotion)
		_, _, _, _, err = k.GetReporterStake(ctx, to)
		require.ErrorIs(t, err, types.ErrReporterSelfDemoting)
		flagged, err := k.StakeRecalcFlag.Has(ctx, from.Bytes())
		require.NoError(t, err)
		require.False(t, flagged)
	})
}

func TestPendingSwitchCancelSnapshotsOutgoingOnce(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)
	demoting, target, source := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	stay, a, b, c := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	setReporter(t, k, ctx, demoting)
	setReporter(t, k, ctx, target)
	setReporter(t, k, ctx, source)
	require.NoError(t, k.Selectors.Set(ctx, stay.Bytes(), types.NewSelection(source, 1)))
	selectors := []sdk.AccAddress{a, b, c}
	for _, sel := range selectors {
		require.NoError(t, k.Selectors.Set(ctx, sel.Bytes(), types.NewSelection(source, 1)))
		setOutgoingPending(t, k, ctx, source, sel, demoting, 50)
	}
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, source.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount: 3, OutgoingMinUnlock: 50,
	}))
	setOutgoingPending(t, k, ctx, demoting, demoting, target, 1)
	require.NoError(t, k.Selectors.Set(ctx, demoting.Bytes(), types.NewSelection(demoting, 1)))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, demoting.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount: 1, OutgoingMinUnlock: 1, IncomingCount: 3, IncomingMinUnlock: 50,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount: 1, IncomingMinUnlock: 1,
	}))

	stayAmt := math.NewInt(100)
	each := math.NewInt(40)
	mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
		if addr.Equals(stay) {
			return stayAmt
		}
		for _, sel := range selectors {
			if addr.Equals(sel) {
				return each
			}
		}
		return math.NewInt(7)
	})

	_, err := k.ReporterStake(ctx, target, nil)
	require.NoError(t, err)

	require.Equal(t, []uint64{1}, stakeSnapshotVersions(t, k, ctx, source.Bytes(), 100))
	snap, err := k.GetDelegationsAmount(ctx, source.Bytes(), 100)
	require.NoError(t, err)
	require.True(t, snap.Total.Equal(stayAmt.Add(each).Add(each).Add(each)))
	for _, sel := range selectors {
		require.Len(t, originsFor(snap, sel), 1)
		has, hasErr := k.OutgoingPendingSwitches.Has(ctx, collections.Join(source.Bytes(), sel.Bytes()))
		require.NoError(t, hasErr)
		require.False(t, has)
	}
	require.Len(t, originsFor(snap, stay), 1)
}

func TestPendingSwitchDropRestoresOnlyOneDeparture(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)
	from, gone, kept := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	returning, stillLeaving, stay := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	setReporter(t, k, ctx, from)
	setReporter(t, k, ctx, kept)
	require.NoError(t, k.Selectors.Set(ctx, stay.Bytes(), types.NewSelection(from, 1)))
	require.NoError(t, k.Selectors.Set(ctx, returning.Bytes(), types.NewSelection(from, 1)))
	require.NoError(t, k.Selectors.Set(ctx, stillLeaving.Bytes(), types.NewSelection(from, 1)))
	setOutgoingPending(t, k, ctx, from, returning, gone, 50)
	setOutgoingPending(t, k, ctx, from, stillLeaving, kept, 500)
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, from.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount: 2, OutgoingMinUnlock: 50,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, kept.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount: 1, IncomingMinUnlock: 500,
	}))
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, 1))

	stayAmt := math.NewInt(10)
	returnAmt := math.NewInt(20)
	leaveAmt := math.NewInt(30)
	mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
		switch {
		case addr.Equals(stay):
			return stayAmt
		case addr.Equals(returning):
			return returnAmt
		default:
			return leaveAmt
		}
	})

	_, err := k.ReporterStake(ctx, from, nil)
	require.NoError(t, err)

	snap, err := k.GetDelegationsAmount(ctx, from.Bytes(), 100)
	require.NoError(t, err)
	require.True(t, snap.Total.Equal(stayAmt.Add(returnAmt)))
	require.Len(t, originsFor(snap, returning), 1)
	require.Len(t, originsFor(snap, stay), 1)
	require.Empty(t, originsFor(snap, stillLeaving))
	require.Equal(t, []uint64{1}, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 100))
	has, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(from.Bytes(), returning.Bytes()))
	require.NoError(t, err)
	require.False(t, has)
	has, err = k.OutgoingPendingSwitches.Has(ctx, collections.Join(from.Bytes(), stillLeaving.Bytes()))
	require.NoError(t, err)
	require.True(t, has)
}

func TestPendingSwitchDropLeavesDisputeLockedSelectorOut(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	now := time.Now().UTC().Truncate(time.Second)
	ctx = ctx.WithBlockTime(now).WithBlockHeight(100)
	from, missing, stay, locked := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	setReporter(t, k, ctx, from)
	require.NoError(t, k.Selectors.Set(ctx, stay.Bytes(), types.NewSelection(from, 1)))
	future := now.Add(3 * time.Hour)
	sel := types.NewSelection(from, 1)
	sel.DisputeLockedUntil = future
	sel.SwitchOutLockedUntilBlock = 50
	require.NoError(t, k.Selectors.Set(ctx, locked.Bytes(), sel))
	setOutgoingPending(t, k, ctx, from, locked, missing, 50)
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, from.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount: 1, OutgoingMinUnlock: 50,
	}))
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, 1))
	stayAmt := math.NewInt(15)
	lockedAmt := math.NewInt(90)
	mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
		if addr.Equals(stay) {
			return stayAmt
		}
		return lockedAmt
	})

	_, err := k.ReporterStake(ctx, from, nil)
	require.NoError(t, err)

	snap, err := k.GetDelegationsAmount(ctx, from.Bytes(), 100)
	require.NoError(t, err)
	require.True(t, snap.Total.Equal(stayAmt))
	require.Empty(t, originsFor(snap, locked))
	require.Len(t, originsFor(snap, stay), 1)
	recalcAt, err := k.RecalcAtTime.Get(ctx, from.Bytes())
	require.NoError(t, err)
	require.Equal(t, future.Unix(), recalcAt)
	got, err := k.Selectors.Get(ctx, locked.Bytes())
	require.NoError(t, err)
	require.Equal(t, from.Bytes(), got.Reporter)
	require.True(t, got.DisputeLockedUntil.Equal(future))
	require.Zero(t, got.SwitchOutLockedUntilBlock)
	has, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(from.Bytes(), locked.Bytes()))
	require.NoError(t, err)
	require.False(t, has)
}

func TestPendingSwitchEarlyReturnDoesNotRestore(t *testing.T) {
	storedTotal := math.NewInt(999)

	t.Run("missing selector", func(t *testing.T) {
		k, _, _, _, _, ctx, _ := setupKeeper(t)
		ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)
		from, incoming, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
		setReporter(t, k, ctx, from)
		setReporter(t, k, ctx, incoming)
		setOutgoingPending(t, k, ctx, from, selector, incoming, 1)
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, from.Bytes(), types.ReporterPendingSwitchHead{
			OutgoingCount: 1, OutgoingMinUnlock: 1,
		}))
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, incoming.Bytes(), types.ReporterPendingSwitchHead{
			IncomingCount: 1, IncomingMinUnlock: 1,
		}))
		require.NoError(t, k.StakeSnapshots.Set(ctx, collections.Join3(from.Bytes(), uint64(4), uint64(1)), types.DelegationsAmounts{
			Total: storedTotal,
			TokenOrigins: []*types.TokenOriginInfo{{
				DelegatorAddress: selector.Bytes(),
				ValidatorAddress: sdk.ValAddress(selector).Bytes(),
				Amount:           storedTotal,
			}},
		}))
		require.NoError(t, k.FlagStakeRecalc(ctx, from))

		_, err := k.ReporterStake(ctx, incoming, nil)
		require.NoError(t, err)

		got, err := k.StakeSnapshots.Get(ctx, collections.Join3(from.Bytes(), uint64(4), uint64(1)))
		require.NoError(t, err)
		require.True(t, got.Total.Equal(storedTotal))
		require.Len(t, originsFor(got, selector), 1)
		require.Empty(t, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 100))
		flagged, err := k.StakeRecalcFlag.Has(ctx, from.Bytes())
		require.NoError(t, err)
		require.True(t, flagged)
		_, err = k.Selectors.Get(ctx, selector.Bytes())
		require.ErrorIs(t, err, collections.ErrNotFound)
	})

	t.Run("selection points elsewhere", func(t *testing.T) {
		k, sk, _, _, _, ctx, _ := setupKeeper(t)
		ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)
		from, target, elsewhere, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
		stay := sample.AccAddressBytes()
		setReporter(t, k, ctx, from)
		setReporter(t, k, ctx, target)
		require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), types.NewSelection(elsewhere, 1)))
		require.NoError(t, k.Selectors.Set(ctx, stay.Bytes(), types.NewSelection(from, 1)))
		setOutgoingPending(t, k, ctx, from, selector, target, 1)
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, from.Bytes(), types.ReporterPendingSwitchHead{
			OutgoingCount: 1, OutgoingMinUnlock: 1,
		}))
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
			IncomingCount: 1, IncomingMinUnlock: 1,
		}))
		require.NoError(t, k.StakeSnapshots.Set(ctx, collections.Join3(from.Bytes(), uint64(100), uint64(1)), types.DelegationsAmounts{
			Total: storedTotal,
			TokenOrigins: []*types.TokenOriginInfo{{
				DelegatorAddress: selector.Bytes(),
				ValidatorAddress: sdk.ValAddress(selector).Bytes(),
				Amount:           storedTotal,
			}},
		}))
		require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, 1))
		mockBondedStake(sk, func(sdk.AccAddress) math.Int { return math.NewInt(10) })

		_, err := k.ReporterStake(ctx, from, nil)
		require.NoError(t, err)

		got, err := k.StakeSnapshots.Get(ctx, collections.Join3(from.Bytes(), uint64(100), uint64(1)))
		require.NoError(t, err)
		require.True(t, got.Total.Equal(storedTotal))
		require.Len(t, originsFor(got, selector), 1)
		require.Equal(t, []uint64{1}, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 100))
		sel, err := k.Selectors.Get(ctx, selector.Bytes())
		require.NoError(t, err)
		require.Equal(t, elsewhere.Bytes(), sel.Reporter)
		has, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(from.Bytes(), selector.Bytes()))
		require.NoError(t, err)
		require.False(t, has)
	})
}

func TestPendingSwitchCancelDoesNotRestoreDeletedOrMoved(t *testing.T) {
	storedTotal := math.NewInt(999)

	seed := func(t *testing.T) (keeper.Keeper, *mocks.StakingKeeper, sdk.Context, sdk.AccAddress, sdk.AccAddress, sdk.AccAddress, sdk.AccAddress) {
		t.Helper()
		k, sk, _, _, _, ctx, _ := setupKeeper(t)
		ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)
		demoting, target, source, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
		setReporter(t, k, ctx, demoting)
		setReporter(t, k, ctx, target)
		setReporter(t, k, ctx, source)
		setOutgoingPending(t, k, ctx, source, selector, demoting, 50)
		setOutgoingPending(t, k, ctx, demoting, demoting, target, 1)
		require.NoError(t, k.Selectors.Set(ctx, demoting.Bytes(), types.NewSelection(demoting, 1)))
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, source.Bytes(), types.ReporterPendingSwitchHead{
			OutgoingCount: 1, OutgoingMinUnlock: 50,
		}))
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, demoting.Bytes(), types.ReporterPendingSwitchHead{
			OutgoingCount: 1, OutgoingMinUnlock: 1, IncomingCount: 1, IncomingMinUnlock: 50,
		}))
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
			IncomingCount: 1, IncomingMinUnlock: 1,
		}))
		require.NoError(t, k.StakeSnapshots.Set(ctx, collections.Join3(source.Bytes(), uint64(4), uint64(1)), types.DelegationsAmounts{
			Total: storedTotal,
			TokenOrigins: []*types.TokenOriginInfo{{
				DelegatorAddress: selector.Bytes(),
				ValidatorAddress: sdk.ValAddress(selector).Bytes(),
				Amount:           storedTotal,
			}},
		}))
		require.NoError(t, k.FlagStakeRecalc(ctx, source))
		mockBondedStake(sk, func(sdk.AccAddress) math.Int { return math.NewInt(25) })
		return k, sk, ctx, demoting, target, source, selector
	}

	t.Run("deleted selector", func(t *testing.T) {
		k, _, ctx, _, target, source, selector := seed(t)
		_, err := k.ReporterStake(ctx, target, nil)
		require.NoError(t, err)

		got, err := k.StakeSnapshots.Get(ctx, collections.Join3(source.Bytes(), uint64(4), uint64(1)))
		require.NoError(t, err)
		require.True(t, got.Total.Equal(storedTotal))
		require.Empty(t, stakeSnapshotVersions(t, k, ctx, source.Bytes(), 100))
		flagged, err := k.StakeRecalcFlag.Has(ctx, source.Bytes())
		require.NoError(t, err)
		require.True(t, flagged)
		_, err = k.Selectors.Get(ctx, selector.Bytes())
		require.ErrorIs(t, err, collections.ErrNotFound)
	})

	t.Run("selection points elsewhere", func(t *testing.T) {
		k, _, ctx, _, target, source, selector := seed(t)
		elsewhere := sample.AccAddressBytes()
		require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), types.NewSelection(elsewhere, 1)))

		_, err := k.ReporterStake(ctx, target, nil)
		require.NoError(t, err)

		got, err := k.StakeSnapshots.Get(ctx, collections.Join3(source.Bytes(), uint64(4), uint64(1)))
		require.NoError(t, err)
		require.True(t, got.Total.Equal(storedTotal))
		require.Len(t, originsFor(got, selector), 1)
		require.Empty(t, stakeSnapshotVersions(t, k, ctx, source.Bytes(), 100))
		flagged, err := k.StakeRecalcFlag.Has(ctx, source.Bytes())
		require.NoError(t, err)
		require.True(t, flagged)
		sel, err := k.Selectors.Get(ctx, selector.Bytes())
		require.NoError(t, err)
		require.Equal(t, elsewhere.Bytes(), sel.Reporter)
	})
}

func TestPendingSwitchCancelClearIsLastRecalcFlagWrite(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	now := time.Now().UTC().Truncate(time.Second)
	ctx = ctx.WithBlockTime(now).WithBlockHeight(100)
	demoting, target, source := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	setReporter(t, k, ctx, demoting)
	setReporter(t, k, ctx, target)
	setReporter(t, k, ctx, source)
	sel := types.NewSelection(source, 1)
	sel.DisputeLockedUntil = now.Add(-time.Hour)
	sel.SwitchOutLockedUntilBlock = 40
	require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), sel))
	setOutgoingPending(t, k, ctx, source, selector, demoting, 40)
	setOutgoingPending(t, k, ctx, demoting, demoting, target, 1)
	require.NoError(t, k.Selectors.Set(ctx, demoting.Bytes(), types.NewSelection(demoting, 1)))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, source.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount: 1, OutgoingMinUnlock: 40,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, demoting.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount: 1, OutgoingMinUnlock: 1, IncomingCount: 1, IncomingMinUnlock: 40,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount: 1, IncomingMinUnlock: 1,
	}))
	require.NoError(t, k.FlagStakeRecalc(ctx, source))
	amount := math.NewInt(60)
	mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
		if addr.Equals(selector) {
			return amount
		}
		return math.NewInt(5)
	})

	_, err := k.ReporterStake(ctx, target, nil)
	require.NoError(t, err)

	flagged, err := k.StakeRecalcFlag.Has(ctx, source.Bytes())
	require.NoError(t, err)
	require.False(t, flagged, "the restore snapshot clears the flag after the walk sets it")
	snap, err := k.GetDelegationsAmount(ctx, source.Bytes(), 100)
	require.NoError(t, err)
	require.True(t, snap.Total.Equal(amount))
	require.Len(t, originsFor(snap, selector), 1)
	require.Equal(t, []uint64{1}, stakeSnapshotVersions(t, k, ctx, source.Bytes(), 100))
}

func TestPendingSwitchCancelRestoresJailedAndSelfDemoting(t *testing.T) {
	t.Run("jailed outgoing reporter", func(t *testing.T) {
		k, sk, _, _, _, ctx, _ := setupKeeper(t)
		ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)
		demoting, target, source, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
		jailed := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "jailed")
		jailed.Jailed = true
		require.NoError(t, k.Reporters.Set(ctx, source.Bytes(), jailed))
		setReporter(t, k, ctx, demoting)
		setReporter(t, k, ctx, target)
		require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), types.NewSelection(source, 1)))
		setOutgoingPending(t, k, ctx, source, selector, demoting, 50)
		setOutgoingPending(t, k, ctx, demoting, demoting, target, 1)
		require.NoError(t, k.Selectors.Set(ctx, demoting.Bytes(), types.NewSelection(demoting, 1)))
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, source.Bytes(), types.ReporterPendingSwitchHead{
			OutgoingCount: 1, OutgoingMinUnlock: 50,
		}))
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, demoting.Bytes(), types.ReporterPendingSwitchHead{
			OutgoingCount: 1, OutgoingMinUnlock: 1, IncomingCount: 1, IncomingMinUnlock: 50,
		}))
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
			IncomingCount: 1, IncomingMinUnlock: 1,
		}))
		amount := math.NewInt(80)
		mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
			if addr.Equals(selector) {
				return amount
			}
			return math.NewInt(3)
		})

		_, err := k.ReporterStake(ctx, target, nil)
		require.NoError(t, err)

		snap, err := k.GetDelegationsAmount(ctx, source.Bytes(), 100)
		require.NoError(t, err)
		require.True(t, snap.Total.Equal(amount))
		require.Len(t, originsFor(snap, selector), 1)
		got, err := k.Reporters.Get(ctx, source.Bytes())
		require.NoError(t, err)
		require.True(t, got.Jailed)
		_, _, _, _, err = k.GetReporterStake(ctx, source)
		require.ErrorIs(t, err, types.ErrReporterJailed)
		_, err = k.ReporterStake(ctx, source, nil)
		require.ErrorIs(t, err, types.ErrReporterJailed)
		snap, err = k.GetDelegationsAmount(ctx, source.Bytes(), 100)
		require.NoError(t, err)
		require.True(t, snap.Total.Equal(amount))
	})

	t.Run("outgoing reporter already self-demoting", func(t *testing.T) {
		k, sk, _, _, _, ctx, _ := setupKeeper(t)
		ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)
		demoting, target, source, other := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
		selector := sample.AccAddressBytes()
		setReporter(t, k, ctx, demoting)
		setReporter(t, k, ctx, target)
		setReporter(t, k, ctx, source)
		setReporter(t, k, ctx, other)
		require.NoError(t, k.Selectors.Set(ctx, source.Bytes(), types.NewSelection(source, 1)))
		require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), types.NewSelection(source, 1)))
		setOutgoingPending(t, k, ctx, source, source, other, 1)
		setOutgoingPending(t, k, ctx, source, selector, demoting, 50)
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, source.Bytes(), types.ReporterPendingSwitchHead{
			OutgoingCount: 2, OutgoingMinUnlock: 1,
		}))
		setOutgoingPending(t, k, ctx, demoting, demoting, target, 1)
		require.NoError(t, k.Selectors.Set(ctx, demoting.Bytes(), types.NewSelection(demoting, 1)))
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, demoting.Bytes(), types.ReporterPendingSwitchHead{
			OutgoingCount: 1, OutgoingMinUnlock: 1, IncomingCount: 1, IncomingMinUnlock: 50,
		}))
		require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
			IncomingCount: 1, IncomingMinUnlock: 1,
		}))
		ownAmt := math.NewInt(80)
		selAmt := math.NewInt(50)
		mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
			switch {
			case addr.Equals(source):
				return ownAmt
			case addr.Equals(selector):
				return selAmt
			default:
				return math.NewInt(3)
			}
		})

		_, err := k.ReporterStake(ctx, target, nil)
		require.NoError(t, err)

		snap, err := k.GetDelegationsAmount(ctx, source.Bytes(), 100)
		require.NoError(t, err)
		require.True(t, snap.Total.Equal(selAmt))
		require.Len(t, originsFor(snap, selector), 1)
		require.Empty(t, originsFor(snap, source))
		has, err := k.Reporters.Has(ctx, source.Bytes())
		require.NoError(t, err)
		require.True(t, has)
		has, err = k.OutgoingPendingSwitches.Has(ctx, collections.Join(source.Bytes(), source.Bytes()))
		require.NoError(t, err)
		require.True(t, has)
		ownSel, err := k.Selectors.Get(ctx, source.Bytes())
		require.NoError(t, err)
		require.Equal(t, source.Bytes(), ownSel.Reporter)
		_, _, _, _, err = k.GetReporterStake(ctx, source)
		require.ErrorIs(t, err, types.ErrReporterSelfDemoting)
		has, err = k.OutgoingPendingSwitches.Has(ctx, collections.Join(source.Bytes(), selector.Bytes()))
		require.NoError(t, err)
		require.False(t, has)
	})
}

func TestPendingSwitchCancelMissingOutgoingSkipsSnapshot(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)
	demoting, target, source, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	setReporter(t, k, ctx, demoting)
	setReporter(t, k, ctx, target)
	require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), types.NewSelection(source, 1)))
	sel, err := k.Selectors.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	sel.SwitchOutLockedUntilBlock = 50
	require.NoError(t, k.Selectors.Set(ctx, selector.Bytes(), sel))
	setOutgoingPending(t, k, ctx, source, selector, demoting, 50)
	setOutgoingPending(t, k, ctx, demoting, demoting, target, 1)
	require.NoError(t, k.Selectors.Set(ctx, demoting.Bytes(), types.NewSelection(demoting, 1)))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, source.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount: 1, OutgoingMinUnlock: 50,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, demoting.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount: 1, OutgoingMinUnlock: 1, IncomingCount: 1, IncomingMinUnlock: 50,
	}))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount: 1, IncomingMinUnlock: 1,
	}))
	stored := math.NewInt(999)
	require.NoError(t, k.StakeSnapshots.Set(ctx, collections.Join3(source.Bytes(), uint64(4), uint64(1)), types.DelegationsAmounts{Total: stored}))
	require.NoError(t, k.FlagStakeRecalc(ctx, source))
	mockBondedStake(sk, func(sdk.AccAddress) math.Int { return math.NewInt(25) })

	_, err = k.ReporterStake(ctx, target, nil)
	require.NoError(t, err)

	got, err := k.StakeSnapshots.Get(ctx, collections.Join3(source.Bytes(), uint64(4), uint64(1)))
	require.NoError(t, err)
	require.True(t, got.Total.Equal(stored))
	require.Empty(t, stakeSnapshotVersions(t, k, ctx, source.Bytes(), 100))
	flagged, err := k.StakeRecalcFlag.Has(ctx, source.Bytes())
	require.NoError(t, err)
	require.True(t, flagged)
	has, err := k.Reporters.Has(ctx, source.Bytes())
	require.NoError(t, err)
	require.False(t, has)
	has, err = k.OutgoingPendingSwitches.Has(ctx, collections.Join(source.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.False(t, has)
	gotSel, err := k.Selectors.Get(ctx, selector.Bytes())
	require.NoError(t, err)
	require.Equal(t, source.Bytes(), gotSel.Reporter)
	require.Zero(t, gotSel.SwitchOutLockedUntilBlock)
}

// TestFinalizePendingSwitchLeavesOutgoingRecalcFlag checks the success path.
// Scheduling already wrote the exclusion snapshot. Finalization leaves the
// outgoing StakeRecalcFlag as it found it and flags the destination.
func TestFinalizePendingSwitchLeavesOutgoingRecalcFlag(t *testing.T) {
	for _, tc := range []struct {
		name        string
		setOutgoing bool
	}{
		{name: "clear flag stays clear", setOutgoing: false},
		{name: "flag set while pending stays set", setOutgoing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, sk, _, _, _, ms, ctx := setupMsgServer(t)
			ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(10)
			from, to := sample.AccAddressBytes(), sample.AccAddressBytes()
			departing := sample.AccAddressBytes()
			setReporter(t, k, ctx, from)
			setReporter(t, k, ctx, to)
			require.NoError(t, k.Selectors.Set(ctx, departing.Bytes(), types.NewSelection(from, 1)))
			require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, 1))
			mockBondedStake(sk, func(sdk.AccAddress) math.Int { return math.NewInt(1_000_000) })

			_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{
				SelectorAddress: departing.String(),
				ReporterAddress: to.String(),
			})
			require.NoError(t, err)
			holdSwitchPending(t, k, ctx, from, departing, 1_000)
			scheduled := countStakeSnapshots(t, k, ctx)
			require.Equal(t, []uint64{1}, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 10))

			// A destination report while the switch is pending clears the schedule-time flag.
			require.NoError(t, k.StakeRecalcFlag.Remove(ctx, to.Bytes()))
			if tc.setOutgoing {
				require.NoError(t, k.FlagStakeRecalc(ctx, from))
			}

			ctx = ctx.WithBlockHeight(1_001)
			_, _, _, _, err = k.GetReporterStake(ctx, to)
			require.NoError(t, err)

			sel, err := k.Selectors.Get(ctx, departing.Bytes())
			require.NoError(t, err)
			require.Equal(t, to.Bytes(), sel.Reporter)
			has, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(from.Bytes(), departing.Bytes()))
			require.NoError(t, err)
			require.False(t, has)

			outgoing, err := k.StakeRecalcFlag.Has(ctx, from.Bytes())
			require.NoError(t, err)
			require.Equal(t, tc.setOutgoing, outgoing)
			destination, err := k.StakeRecalcFlag.Has(ctx, to.Bytes())
			require.NoError(t, err)
			require.True(t, destination)
			require.Equal(t, scheduled, countStakeSnapshots(t, k, ctx))
			require.Empty(t, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 1_001))
		})
	}
}

// TestFinalizePendingSwitchIncludesSelectorOnNextDestinationReport is a destination
// that snapshotted while the switch was pending. That snapshot excludes the
// selector and clears the schedule-time flag. The first report after unlock
// finalizes first, so the destination flag makes that report include the selector.
func TestFinalizePendingSwitchIncludesSelectorOnNextDestinationReport(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	now := time.Now().UTC().Truncate(time.Second)
	ctx = ctx.WithBlockTime(now).WithBlockHeight(10)
	from, to := sample.AccAddressBytes(), sample.AccAddressBytes()
	departing := sample.AccAddressBytes()
	toAmt := math.NewInt(400_000)
	departAmt := math.NewInt(1_000_000)
	setReporter(t, k, ctx, from)
	setReporter(t, k, ctx, to)
	require.NoError(t, k.Selectors.Set(ctx, departing.Bytes(), types.NewSelection(from, 1)))
	require.NoError(t, k.Selectors.Set(ctx, to.Bytes(), types.NewSelection(to, 1)))
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, 1))
	mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
		if addr.Equals(to) {
			return toAmt
		}
		return departAmt
	})

	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{
		SelectorAddress: departing.String(),
		ReporterAddress: to.String(),
	})
	require.NoError(t, err)
	holdSwitchPending(t, k, ctx, from, departing, 1_000)
	outgoingBefore := countStakeSnapshots(t, k, ctx)

	ctx = ctx.WithBlockHeight(11)
	before, beforeRef, err := k.ReporterStakeWithSnapshot(ctx, to)
	require.NoError(t, err)
	require.True(t, before.Equal(toAmt))
	require.Equal(t, uint64(11), beforeRef.Block)
	early, err := k.GetReportStakeSnapshot(ctx, to.Bytes(), 11, beforeRef)
	require.NoError(t, err)
	require.Empty(t, originsFor(early, departing))
	flagged, err := k.StakeRecalcFlag.Has(ctx, to.Bytes())
	require.NoError(t, err)
	require.False(t, flagged, "the pre-unlock report clears the schedule-time flag")
	require.NoError(t, k.FlagStakeRecalc(ctx, from))

	ctx = ctx.WithBlockHeight(1_001).WithBlockTime(now.Add(time.Minute))
	after, afterRef, err := k.ReporterStakeWithSnapshot(ctx, to)
	require.NoError(t, err)
	require.True(t, after.Equal(toAmt.Add(departAmt)))
	require.Equal(t, uint64(1_001), afterRef.Block)
	require.NotEqual(t, beforeRef, afterRef)
	included, err := k.GetReportStakeSnapshot(ctx, to.Bytes(), 1_001, afterRef)
	require.NoError(t, err)
	require.Len(t, originsFor(included, departing), 1)
	require.True(t, originsFor(included, departing)[0].Amount.Equal(departAmt))
	stillEarly, err := k.GetDelegationsAmount(ctx, to.Bytes(), 11)
	require.NoError(t, err)
	require.True(t, stillEarly.Total.Equal(toAmt))
	require.Empty(t, originsFor(stillEarly, departing))

	sel, err := k.Selectors.Get(ctx, departing.Bytes())
	require.NoError(t, err)
	require.Equal(t, to.Bytes(), sel.Reporter)
	outgoing, err := k.StakeRecalcFlag.Has(ctx, from.Bytes())
	require.NoError(t, err)
	require.True(t, outgoing, "finalization leaves the outgoing flag set during the pending window")
	require.Equal(t, []uint64{1}, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 10))
	require.Empty(t, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 11))
	require.Empty(t, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 1_001))
	require.Equal(t, outgoingBefore+2, countStakeSnapshots(t, k, ctx), "the two new rows are the destination reports")
}
