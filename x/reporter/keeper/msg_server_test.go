package keeper_test

import (
	"bytes"
	"context"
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
	storetypes "cosmossdk.io/store/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

func setupMsgServer(tb testing.TB) (keeper.Keeper, *mocks.StakingKeeper, *mocks.BankKeeper, *mocks.RegistryKeeper, *mocks.AccountKeeper, types.MsgServer, sdk.Context) {
	tb.Helper()
	k, sk, bk, rk, ak, ctx, _ := setupKeeper(tb)
	return k, sk, bk, rk, ak, keeper.NewMsgServerImpl(k), ctx
}

// mockMaxValidators lets a stake walk read the bonded-validator cap. Selectors
// with an outgoing switch are skipped after this call.
func mockMaxValidators(sk *mocks.StakingKeeper) {
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet).Maybe()
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil).Maybe()
}

// holdSwitchPending raises a scheduled handoff's unlock so a later report does not finalize it.
// The default oracle mock returns unlock 0, which finalizes on the next block.
func holdSwitchPending(t *testing.T, k keeper.Keeper, ctx sdk.Context, from, selector sdk.AccAddress, unlock uint64) {
	t.Helper()
	pk := collections.Join(from.Bytes(), selector.Bytes())
	entry, err := k.OutgoingPendingSwitches.Get(ctx, pk)
	require.NoError(t, err)
	entry.UnlockBlock = unlock
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, pk, entry))

	sel, err := k.Selectors.Get(ctx, selector)
	require.NoError(t, err)
	sel.SwitchOutLockedUntilBlock = unlock
	require.NoError(t, k.Selectors.Set(ctx, selector, sel))

	fromHead, err := k.ReporterPendingSwitchHeads.Get(ctx, from.Bytes())
	require.NoError(t, err)
	fromHead.OutgoingMinUnlock = unlock
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, from.Bytes(), fromHead))

	toHead, err := k.ReporterPendingSwitchHeads.Get(ctx, entry.ToReporter)
	require.NoError(t, err)
	toHead.IncomingMinUnlock = unlock
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, entry.ToReporter, toHead))
}

// mockBondedStake serves one bonded delegation per selector. The returned counter
// increments on every delegation walk, including HasMin and stake snapshots.
func mockBondedStake(sk *mocks.StakingKeeper, amountOf func(sdk.AccAddress) math.Int) *int {
	mockMaxValidators(sk)
	walks := 0
	sk.On("GetValidator", mock.Anything, mock.Anything).Return(func(_ context.Context, val sdk.ValAddress) stakingtypes.Validator {
		amt := amountOf(sdk.AccAddress(val))
		return stakingtypes.Validator{
			OperatorAddress: val.String(),
			Status:          stakingtypes.Bonded,
			Tokens:          amt,
			DelegatorShares: amt.ToLegacyDec(),
		}
	}, nil).Maybe()
	sk.On("IterateDelegatorDelegations", mock.Anything, mock.Anything, mock.AnythingOfType("func(types.Delegation) bool")).
		Return(nil).
		Run(func(args mock.Arguments) {
			walks++
			del := args.Get(1).(sdk.AccAddress)
			fn := args.Get(2).(func(stakingtypes.Delegation) bool)
			amt := amountOf(del)
			fn(stakingtypes.Delegation{
				DelegatorAddress: del.String(),
				ValidatorAddress: sdk.ValAddress(del).String(),
				Shares:           amt.ToLegacyDec(),
			})
		}).Maybe()
	return &walks
}

func selectorShareAmount(shares []*types.SelectorShare, addr sdk.AccAddress) (math.Int, bool) {
	for _, share := range shares {
		if share != nil && bytes.Equal(share.SelectorAddress, addr.Bytes()) {
			return share.Amount, true
		}
	}
	return math.Int{}, false
}

func TestMsgServer(t *testing.T) {
	k, sk, bk, rk, ak, ms, ctx := setupMsgServer(t)
	require.NotNil(t, ms)
	require.NotNil(t, ctx)
	require.NotEmpty(t, k)
	require.NotNil(t, sk)
	require.NotNil(t, bk)
	require.NotNil(t, rk)
	require.NotNil(t, ak)
}

func TestCreateReporter(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	addr := sample.AccAddressBytes()
	sk.On("IterateDelegatorDelegations", ctx, addr, mock.Anything).Return(nil)
	_, err := ms.CreateReporter(ctx, &types.MsgCreateReporter{ReporterAddress: addr.String(), CommissionRate: types.DefaultMinCommissionRate, MinTokensRequired: types.DefaultMinLoya, Moniker: "moniker!"})
	require.ErrorContains(t, err, "address does not have min tokens required to be a reporter staked with a BONDED validator")

	ctx = ctx.WithBlockHeight(1)
	sk.On("IterateDelegatorDelegations", ctx, addr, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: addr.String(),
				ValidatorAddress: sdk.ValAddress(addr).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(addr).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}

			sk.On("GetValidator", ctx, sdk.ValAddress(addr)).Return(val, nil)

			if fn(delegation) {
				break
			}
		}
	})

	// _, err = ms.CreateReporter(ctx, &types.MsgCreateReporter{ReporterAddress: addr.String(), CommissionRate: math.LegacyNewDec(1e6 + 1), MinTokensRequired: types.DefaultMinTrb})
	// require.Equal(t, err.Error(), "commission rate must be below 1000000 as that is a 100 percent commission rate")

	_, err = k.Reporters.Get(ctx, addr)
	require.ErrorIs(t, err, collections.ErrNotFound)
	_, err = ms.CreateReporter(ctx, &types.MsgCreateReporter{ReporterAddress: addr.String(), CommissionRate: types.DefaultMinCommissionRate, MinTokensRequired: types.DefaultMinLoya, Moniker: "moniker!"})
	require.NoError(t, err)

	reporter, err := k.Reporters.Get(ctx, addr)
	require.NoError(t, err)
	require.Equal(t, types.DefaultMinCommissionRate, reporter.CommissionRate)
	require.Equal(t, types.DefaultMinLoya, reporter.MinTokensRequired)
	require.Equal(t, "moniker!", reporter.Moniker)
}

func TestSelectReporter(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	selector, reporter := sample.AccAddressBytes(), sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, reporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "moniker")))
	sk.On("IterateDelegatorDelegations", ctx, selector, mock.Anything).Return(nil)
	_, err := ms.SelectReporter(ctx, &types.MsgSelectReporter{SelectorAddress: selector.String(), ReporterAddress: reporter.String()})
	require.ErrorContains(t, err, "reporter's min requirement 1000000 not met by selector")

	ctx = ctx.WithBlockHeight(1)
	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selector.String(),
				ValidatorAddress: sdk.ValAddress(selector).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selector).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}

			sk.On("GetValidator", ctx, sdk.ValAddress(selector)).Return(val, nil)

			if fn(delegation) {
				break
			}
		}
	})
	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 0}))
	_, err = ms.SelectReporter(ctx, &types.MsgSelectReporter{SelectorAddress: selector.String(), ReporterAddress: reporter.String()})
	require.ErrorContains(t, err, "reporter has reached max selectors")

	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 10}))
	_, err = ms.SelectReporter(ctx, &types.MsgSelectReporter{SelectorAddress: selector.String(), ReporterAddress: reporter.String()})
	require.NoError(t, err)

	selection, err := k.Selectors.Get(ctx, selector)
	require.NoError(t, err)
	require.True(t, bytes.Equal(reporter.Bytes(), selection.Reporter))
}

func TestSelectReporterRejectsDemotingTarget(t *testing.T) {
	k, _, _, _, _, ms, ctx := setupMsgServer(t)
	selector, demoting, dest := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, demoting, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "demoting")))
	require.NoError(t, k.Selectors.Set(ctx, demoting, types.NewSelection(demoting, 1)))

	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(demoting.Bytes(), demoting.Bytes()), types.PendingSwitchEntry{
		ToReporter:  dest.Bytes(),
		UnlockBlock: 100,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(dest.Bytes(), demoting.Bytes()), demoting.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, demoting.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 100,
	}))

	_, err := ms.SelectReporter(ctx, &types.MsgSelectReporter{
		SelectorAddress: selector.String(),
		ReporterAddress: demoting.String(),
	})
	require.ErrorIs(t, err, types.ErrReporterSelfDemoting)
	has, err := k.Selectors.Has(ctx, selector)
	require.NoError(t, err)
	require.False(t, has, "SelectReporter must not write a Selection onto a demoting reporter")
}

func TestSelectReporterRejectsWhenIncomingPendingWouldExceedMaxSelectors(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockHeight(1)

	target, source := sample.AccAddressBytes(), sample.AccAddressBytes()
	selOnTarget, selPending, selNew := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()

	require.NoError(t, k.Reporters.Set(ctx, target, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "target")))
	require.NoError(t, k.Reporters.Set(ctx, source, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "source")))
	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 2}))
	require.NoError(t, k.Selectors.Set(ctx, selOnTarget, types.NewSelection(target, 1)))
	require.NoError(t, k.Selectors.Set(ctx, selPending, types.NewSelection(source, 1)))
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(source.Bytes(), selPending.Bytes()), types.PendingSwitchEntry{
		ToReporter:  target.Bytes(),
		UnlockBlock: 100,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(target.Bytes(), selPending.Bytes()), source.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount:     1,
		IncomingMinUnlock: 100,
	}))

	sk.On("IterateDelegatorDelegations", ctx, selNew, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selNew.String(),
				ValidatorAddress: sdk.ValAddress(selNew).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selNew).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}
			sk.On("GetValidator", ctx, sdk.ValAddress(selNew)).Return(val, nil)
			if fn(delegation) {
				break
			}
		}
	})

	_, err := ms.SelectReporter(ctx, &types.MsgSelectReporter{SelectorAddress: selNew.String(), ReporterAddress: target.String()})
	require.ErrorContains(t, err, "reporter has reached max selectors")
}

func TestSwitchReporter(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now())
	selector, reporter, reporter2 := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()

	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporter, 1)))
	require.NoError(t, k.Reporters.Set(ctx, reporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r1")))
	// reporter2 does not exist
	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: reporter2.String()})
	require.ErrorIs(t, err, collections.ErrNotFound)

	require.NoError(t, k.Reporters.Set(ctx, reporter2, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "moniker")))
	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 0}))

	_, err = ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: reporter2.String()})
	require.ErrorContains(t, err, "reporter has reached max selectors")

	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 1}))
	sk.On("IterateDelegatorDelegations", ctx, selector, mock.Anything).Return(nil)
	_, err = ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: reporter2.String()})
	require.ErrorContains(t, err, "reporter's min requirement of 1000000 not met by selector.")

	ctx = ctx.WithBlockHeight(1)
	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selector.String(),
				ValidatorAddress: sdk.ValAddress(selector).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selector).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}

			sk.On("GetValidator", ctx, sdk.ValAddress(selector)).Return(val, nil)

			if fn(delegation) {
				break
			}
		}
	})
	// no previous reports
	mockMaxValidators(sk)
	_, err = ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: reporter2.String()})
	require.NoError(t, err)

	selection, err := k.Selectors.Get(ctx, selector)
	require.NoError(t, err)
	require.True(t, bytes.Equal(reporter.Bytes(), selection.Reporter))
	pk := collections.Join(reporter.Bytes(), selector.Bytes())
	has, err := k.OutgoingPendingSwitches.Has(ctx, pk)
	require.NoError(t, err)
	require.True(t, has)
	ent, err := k.OutgoingPendingSwitches.Get(ctx, pk)
	require.NoError(t, err)
	require.True(t, bytes.Equal(reporter2.Bytes(), ent.ToReporter))
	require.True(t, selection.LockedUntilTime.IsZero())

	ctx = ctx.WithBlockHeight(2)
	_, err = k.ReporterStake(ctx, reporter, []byte{})
	require.NoError(t, err)

	selection, err = k.Selectors.Get(ctx, selector)
	require.NoError(t, err)
	require.True(t, bytes.Equal(reporter2.Bytes(), selection.Reporter))

	_, err = ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: reporter2.String()})
	require.ErrorContains(t, err, "selector is already assigned to this reporter")
}

func TestSwitchReporterRejectsWhenIncomingPendingWouldExceedMaxSelectors(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(10)

	target, source := sample.AccAddressBytes(), sample.AccAddressBytes()
	selOnTarget, selPending, selNew := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()

	require.NoError(t, k.Reporters.Set(ctx, target, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "target")))
	require.NoError(t, k.Reporters.Set(ctx, source, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "source")))
	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 2}))
	require.NoError(t, k.Selectors.Set(ctx, selOnTarget, types.NewSelection(target, 1)))
	require.NoError(t, k.Selectors.Set(ctx, selPending, types.NewSelection(source, 1)))
	require.NoError(t, k.Selectors.Set(ctx, selNew, types.NewSelection(source, 1)))
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(source.Bytes(), selPending.Bytes()), types.PendingSwitchEntry{
		ToReporter:  target.Bytes(),
		UnlockBlock: 100,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(target.Bytes(), selPending.Bytes()), source.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, target.Bytes(), types.ReporterPendingSwitchHead{
		IncomingCount:     1,
		IncomingMinUnlock: 100,
	}))

	sk.On("IterateDelegatorDelegations", ctx, selNew, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selNew.String(),
				ValidatorAddress: sdk.ValAddress(selNew).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selNew).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}
			sk.On("GetValidator", ctx, sdk.ValAddress(selNew)).Return(val, nil)
			if fn(delegation) {
				break
			}
		}
	})

	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selNew.String(), ReporterAddress: target.String()})
	require.ErrorContains(t, err, "reporter has reached max selectors")
}

func TestSwitchReporterRejectsDemotingTarget(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(10)

	selector, demoting, source := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, demoting, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "demoting")))
	require.NoError(t, k.Reporters.Set(ctx, source, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "source")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(source, 1)))
	require.NoError(t, k.Selectors.Set(ctx, demoting, types.NewSelection(demoting, 1)))
	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 10, MaxPendingSwitchesPerReporter: 10}))

	// Target is mid self-demotion (not yet finalized).
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(demoting.Bytes(), demoting.Bytes()), types.PendingSwitchEntry{
		ToReporter:  source.Bytes(),
		UnlockBlock: 100,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(source.Bytes(), demoting.Bytes()), demoting.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, demoting.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 100,
	}))

	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Maybe().Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selector.String(),
				ValidatorAddress: sdk.ValAddress(selector).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selector).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}
			sk.On("GetValidator", ctx, sdk.ValAddress(selector)).Return(val, nil)
			if fn(delegation) {
				break
			}
		}
	})

	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{
		SelectorAddress: selector.String(),
		ReporterAddress: demoting.String(),
	})
	require.ErrorIs(t, err, types.ErrReporterSelfDemoting)
}

func TestSwitchReporterReplacesPendingTargetKeepsUnlock(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(10)
	sel, r1, r2, r3 := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()

	require.NoError(t, k.Selectors.Set(ctx, sel, types.NewSelection(r1, 1)))
	require.NoError(t, k.Reporters.Set(ctx, r1, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r1")))
	require.NoError(t, k.Reporters.Set(ctx, r2, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r2")))
	require.NoError(t, k.Reporters.Set(ctx, r3, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r3")))
	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 10}))

	sk.On("IterateDelegatorDelegations", ctx, sel, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Maybe().Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: sel.String(),
				ValidatorAddress: sdk.ValAddress(sel).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(sel).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}
			sk.On("GetValidator", ctx, sdk.ValAddress(sel)).Return(val, nil)
			if fn(delegation) {
				break
			}
		}
	})

	mockMaxValidators(sk)
	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: sel.String(), ReporterAddress: r2.String()})
	require.NoError(t, err)
	latest, ok, err := k.LatestSelectorSwitch(ctx, sel)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, r1.Bytes(), latest.OriginalReporter)
	require.Equal(t, uint64(10), latest.BeganHeight)
	require.Zero(t, latest.CompletedHeight)
	pk := collections.Join(r1.Bytes(), sel.Bytes())
	ent1, err := k.OutgoingPendingSwitches.Get(ctx, pk)
	require.NoError(t, err)
	unlock := ent1.UnlockBlock

	_, err = ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: sel.String(), ReporterAddress: r3.String()})
	require.NoError(t, err)
	ent2, err := k.OutgoingPendingSwitches.Get(ctx, pk)
	require.NoError(t, err)
	require.Equal(t, unlock, ent2.UnlockBlock)
	require.True(t, bytes.Equal(r3.Bytes(), ent2.ToReporter))

	hasOld, err := k.IncomingPendingSwitchIdx.Has(ctx, collections.Join(r2.Bytes(), sel.Bytes()))
	require.NoError(t, err)
	require.False(t, hasOld)
	hasNew, err := k.IncomingPendingSwitchIdx.Has(ctx, collections.Join(r3.Bytes(), sel.Bytes()))
	require.NoError(t, err)
	require.True(t, hasNew)
	// Replacing the target is the same departure, so the open history row stays one entry.
	switches, err := k.SelectorSwitchesNewestFirst(ctx, sel)
	require.NoError(t, err)
	require.Len(t, switches, 1)
	require.Equal(t, r1.Bytes(), switches[0].OriginalReporter)
	require.Equal(t, uint64(10), switches[0].BeganHeight)
	require.Zero(t, switches[0].CompletedHeight)
}

func TestSwitchReporterRejectsSelfSwitchAfterSelectingAndCreatingReporter(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(1)

	selector := sample.AccAddressBytes()
	initialReporter := sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, initialReporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "initial")))

	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Twice().Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selector.String(),
				ValidatorAddress: sdk.ValAddress(selector).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selector).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}

			sk.On("GetValidator", ctx, sdk.ValAddress(selector)).Return(val, nil)

			if fn(delegation) {
				break
			}
		}
	})

	_, err := ms.SelectReporter(ctx, &types.MsgSelectReporter{
		SelectorAddress: selector.String(),
		ReporterAddress: initialReporter.String(),
	})
	require.NoError(t, err)

	mockMaxValidators(sk)
	_, err = ms.CreateReporter(ctx, &types.MsgCreateReporter{
		ReporterAddress:   selector.String(),
		CommissionRate:    types.DefaultMinCommissionRate,
		MinTokensRequired: types.DefaultMinLoya,
		Moniker:           "self",
	})
	require.NoError(t, err)

	_, err = ms.SwitchReporter(ctx, &types.MsgSwitchReporter{
		SelectorAddress: selector.String(),
		ReporterAddress: selector.String(),
	})
	require.ErrorContains(t, err, "selector and reporter cannot be the same address")

	selection, err := k.Selectors.Get(ctx, selector)
	require.NoError(t, err)
	require.True(t, bytes.Equal(initialReporter.Bytes(), selection.Reporter))
	pk := collections.Join(initialReporter.Bytes(), selector.Bytes())
	has, err := k.OutgoingPendingSwitches.Has(ctx, pk)
	require.NoError(t, err)
	require.True(t, has)

	ctx = ctx.WithBlockHeight(2)
	_, err = k.ReporterStake(ctx, initialReporter, []byte{})
	require.NoError(t, err)

	selection, err = k.Selectors.Get(ctx, selector)
	require.NoError(t, err)
	require.True(t, bytes.Equal(selector.Bytes(), selection.Reporter))

	_, err = k.Reporters.Get(ctx, selector)
	require.NoError(t, err)
}

func TestRemoveSelector(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	reporter, selector := sample.AccAddressBytes(), sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, reporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "moniker")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporter, 1)))

	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selector.String(),
				ValidatorAddress: sdk.ValAddress(selector).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selector).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}

			sk.On("GetValidator", ctx, sdk.ValAddress(selector)).Return(val, nil)

			if fn(delegation) {
				break
			}
		}
	})
	// no previous reports
	_, err := ms.RemoveSelector(ctx, &types.MsgRemoveSelector{
		SelectorAddress: selector.String(),
		AnyAddress:      reporter.String(),
	})
	require.ErrorContains(t, err, "selector can't be removed if reporter's min requirement is met")
	// selector not removed
	_, err = k.Selectors.Get(ctx, selector)
	require.NoError(t, err)

	ctx = ctx.WithBlockHeight(1)
	// selector does not meet min requirement, however reporter is not capped
	sk.On("IterateDelegatorDelegations", ctx, selector, mock.Anything).Return(nil)
	_, err = ms.RemoveSelector(ctx, &types.MsgRemoveSelector{SelectorAddress: selector.String(), AnyAddress: reporter.String()})
	require.ErrorContains(t, err, "selector can only be removed if reporter has reached max selectors and doesn't meet min requirement")

	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 0}))
	_, err = ms.RemoveSelector(ctx, &types.MsgRemoveSelector{SelectorAddress: selector.String(), AnyAddress: reporter.String()})
	require.NoError(t, err)

	_, err = k.Selectors.Get(ctx, selector)
	require.ErrorIs(t, err, collections.ErrNotFound)
}

func TestRemoveSelectorRejectsPendingSwitch(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(1)
	reporter, reporter2, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()

	selectorStake := math.NewInt(1_000_000)
	// Outgoing reporter requires more than the selector has bonded so RemoveSelector is allowed.
	outgoingMin := selectorStake.Add(math.NewInt(1))

	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporter, 1)))
	require.NoError(t, k.Reporters.Set(ctx, reporter, types.NewReporter(types.DefaultMinCommissionRate, outgoingMin, "r1")))
	require.NoError(t, k.Reporters.Set(ctx, reporter2, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r2")))
	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 10}))

	mockSelectorBondedDelegations := func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selector.String(),
				ValidatorAddress: sdk.ValAddress(selector).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selector).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          selectorStake,
				DelegatorShares: math.LegacyNewDec(1_000),
			}
			sk.On("GetValidator", ctx, sdk.ValAddress(selector)).Return(val, nil)
			if fn(delegation) {
				break
			}
		}
	}
	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).
		Return(nil).Run(mockSelectorBondedDelegations)
	mockMaxValidators(sk)

	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: reporter2.String()})
	require.NoError(t, err)

	outPK := collections.Join(reporter.Bytes(), selector.Bytes())
	hasPending, err := k.OutgoingPendingSwitches.Has(ctx, outPK)
	require.NoError(t, err)
	require.True(t, hasPending)

	ent, err := k.OutgoingPendingSwitches.Get(ctx, outPK)
	require.NoError(t, err)
	ent.UnlockBlock = 1000
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, outPK, ent))

	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 0}))
	_, err = ms.RemoveSelector(ctx, &types.MsgRemoveSelector{SelectorAddress: selector.String(), AnyAddress: reporter.String()})
	require.ErrorContains(t, err, "selector cannot be removed while a reporter switch is pending")
	require.ErrorContains(t, err, "switch finalizes after block height 1000")

	_, err = k.Selectors.Get(ctx, selector)
	require.NoError(t, err)

	hasPending, err = k.OutgoingPendingSwitches.Has(ctx, outPK)
	require.NoError(t, err)
	require.True(t, hasPending)
}

func TestRemoveSelectorFinalizesPendingSwitchWhenUnlockReached(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(10)
	reporter, reporter2, selector := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()

	selectorStake := math.NewInt(1_000_000)
	incomingMin := selectorStake.Add(math.NewInt(1))

	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporter, 1)))
	require.NoError(t, k.Reporters.Set(ctx, reporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r1")))
	require.NoError(t, k.Reporters.Set(ctx, reporter2, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "r2")))
	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 10}))

	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selector.String(),
				ValidatorAddress: sdk.ValAddress(selector).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selector).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          selectorStake,
				DelegatorShares: math.LegacyNewDec(1_000),
			}
			sk.On("GetValidator", ctx, sdk.ValAddress(selector)).Return(val, nil)
			if fn(delegation) {
				break
			}
		}
	})
	mockMaxValidators(sk)

	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: reporter2.String()})
	require.NoError(t, err)

	outPK := collections.Join(reporter.Bytes(), selector.Bytes())
	hasPending, err := k.OutgoingPendingSwitches.Has(ctx, outPK)
	require.NoError(t, err)
	require.True(t, hasPending)

	// After finalize, removal is evaluated against the incoming reporter.
	rep2, err := k.Reporters.Get(ctx, reporter2.Bytes())
	require.NoError(t, err)
	rep2.MinTokensRequired = incomingMin
	require.NoError(t, k.Reporters.Set(ctx, reporter2.Bytes(), rep2))
	require.NoError(t, k.Params.Set(ctx, types.Params{MaxSelectors: 0}))

	_, err = ms.RemoveSelector(ctx, &types.MsgRemoveSelector{SelectorAddress: selector.String(), AnyAddress: reporter.String()})
	require.NoError(t, err)

	_, err = k.Selectors.Get(ctx, selector)
	require.ErrorIs(t, err, collections.ErrNotFound)

	hasPending, err = k.OutgoingPendingSwitches.Has(ctx, outPK)
	require.NoError(t, err)
	require.False(t, hasPending)
}

func TestUnjailReporter(t *testing.T) {
	k, _, _, _, _, msg, ctx := setupMsgServer(t)
	addr := sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, addr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "moniker")))
	reporter, err := k.Reporters.Get(ctx, addr)
	require.NoError(t, err)
	require.False(t, reporter.Jailed)
	_, err = msg.UnjailReporter(ctx, &types.MsgUnjailReporter{SignerAddress: addr.String(), ReporterAddress: addr.String()})
	require.ErrorContains(t, err, "cannot unjail an already unjailed reporter")

	reporter.Jailed = true
	reporter.JailedUntil = ctx.BlockTime().Add(time.Hour)
	require.NoError(t, k.Reporters.Set(ctx, addr, reporter))

	_, err = msg.UnjailReporter(ctx, &types.MsgUnjailReporter{SignerAddress: addr.String(), ReporterAddress: addr.String()})
	require.ErrorContains(t, err, "cannot unjail before jail time is up")

	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(time.Hour))
	_, err = msg.UnjailReporter(ctx, &types.MsgUnjailReporter{SignerAddress: addr.String(), ReporterAddress: addr.String()})
	require.NoError(t, err)

	reporter, err = k.Reporters.Get(ctx, addr)
	require.NoError(t, err)
	require.False(t, reporter.Jailed)
}

func TestWithdrawTip(t *testing.T) {
	k, sk, bk, _, ak, msg, ctx := setupMsgServer(t)
	disablePowerCaps(t, k, ctx)
	selector, valAddr := sample.AccAddressBytes(), sdk.ValAddress(sample.AccAddressBytes())

	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(selector, 1)))

	_, err := msg.WithdrawTip(ctx, &types.MsgWithdrawTip{
		SelectorAddress: selector.String(), ValidatorAddress: valAddr.String(),
	})
	require.ErrorIs(t, err, collections.ErrNotFound)

	require.NoError(t, k.SelectorTips.Set(ctx, selector, math.LegacyNewDec(1*1e6)))
	require.NoError(t, k.Reporters.Set(ctx, selector, types.OracleReporter{CommissionRate: types.DefaultMinCommissionRate}))
	require.NoError(t, k.Report.Set(
		ctx, collections.Join([]byte("queryid"), collections.Join(selector.Bytes(), uint64(0))),
		types.DelegationsAmounts{
			TokenOrigins: []*types.TokenOriginInfo{
				{
					DelegatorAddress: selector,
					Amount:           math.OneInt(),
				},
			},
			Total: math.OneInt(),
		}))
	validator := stakingtypes.Validator{Status: stakingtypes.Bonded}
	escrowPoolAddr := sample.AccAddressBytes()
	sk.On("GetValidator", ctx, valAddr).Return(validator, nil)
	sk.On("Delegate", ctx, selector, math.NewInt(1*1e6), stakingtypes.Bonded, validator, false).Return(math.LegacyZeroDec(), nil)
	bk.On("SendCoinsFromModuleToModule", ctx, types.TipsEscrowPool, stakingtypes.BondedPoolName, sdk.NewCoins(sdk.NewCoin("loya", math.NewInt(1*1e6)))).Return(nil)
	ak.On("GetModuleAddress", types.TipsEscrowPool).Return(escrowPoolAddr)
	bk.On("DelegateCoinsFromAccountToModule", ctx, escrowPoolAddr, stakingtypes.BondedPoolName, sdk.NewCoins(sdk.NewCoin("loya", math.NewInt(1*1e6)))).Return(nil)
	_, err = msg.WithdrawTip(ctx, &types.MsgWithdrawTip{SelectorAddress: selector.String(), ValidatorAddress: valAddr.String()})
	require.NoError(t, err)
}

func TestEditReporter(t *testing.T) {
	k, _, _, _, _, msg, ctx := setupMsgServer(t)
	addr := sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, addr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "moniker")))
	reporter, err := k.Reporters.Get(ctx, addr)
	require.NoError(t, err)

	ctx = ctx.WithBlockTime(time.Now())
	// test trying to change commission rate by more than 1%
	_, err = msg.EditReporter(ctx, &types.MsgEditReporter{ReporterAddress: addr.String(), CommissionRate: reporter.CommissionRate.Add(math.LegacyMustNewDecFromStr("0.05")), MinTokensRequired: reporter.MinTokensRequired.Add(math.NewInt(1_000)), Moniker: "caleb"})
	require.ErrorContains(t, err, "commission rate cannot change by more than 1%")

	// test trying to change MinTokensRequired by more than 10%
	_, err = msg.EditReporter(ctx, &types.MsgEditReporter{ReporterAddress: addr.String(), CommissionRate: reporter.CommissionRate.Add(math.LegacyMustNewDecFromStr("0.01")), MinTokensRequired: reporter.MinTokensRequired.Add(math.NewInt(1_000_000)), Moniker: "caleb"})
	require.ErrorContains(t, err, "MinTokensRequired cannot change more than 10%")

	ctx = ctx.WithBlockTime(time.Now())
	_, err = msg.EditReporter(ctx, &types.MsgEditReporter{ReporterAddress: addr.String(), CommissionRate: reporter.CommissionRate.Add(math.LegacyMustNewDecFromStr("0.01")), MinTokensRequired: reporter.MinTokensRequired.Add(math.NewInt(1_000)), Moniker: "caleb"})
	require.NoError(t, err)

	newReporter, err := k.Reporters.Get(ctx, addr)
	require.NoError(t, err)
	require.Equal(t, newReporter.Moniker, "caleb")
	require.Equal(t, newReporter.CommissionRate, reporter.CommissionRate.Add(math.LegacyMustNewDecFromStr("0.01")))
	require.Equal(t, newReporter.MinTokensRequired, reporter.MinTokensRequired.Add(math.NewInt(1_000)))

	// test trying to update the reporter twice in less than 12 hours
	_, err = msg.EditReporter(ctx, &types.MsgEditReporter{ReporterAddress: addr.String(), CommissionRate: reporter.CommissionRate.Add(math.LegacyMustNewDecFromStr("0.01")), MinTokensRequired: reporter.MinTokensRequired.Add(math.NewInt(1_000)), Moniker: "caleb"})
	require.ErrorContains(t, err, "can only update reporters every 12 hours")

	ctx = ctx.WithBlockTime(time.Now().Add(13 * time.Hour))
	_, err = msg.EditReporter(ctx, &types.MsgEditReporter{ReporterAddress: addr.String(), CommissionRate: newReporter.CommissionRate.Add(math.LegacyMustNewDecFromStr("0.01")), MinTokensRequired: newReporter.MinTokensRequired.Add(math.NewInt(1_000)), Moniker: "caleb"})
	require.NoError(t, err)

	newReporter2, err := k.Reporters.Get(ctx, addr)
	require.NoError(t, err)
	require.Equal(t, newReporter2.Moniker, "caleb")
	require.Equal(t, newReporter2.CommissionRate, newReporter.CommissionRate.Add(math.LegacyMustNewDecFromStr("0.01")))
	require.Equal(t, newReporter2.MinTokensRequired, newReporter.MinTokensRequired.Add(math.NewInt(1_000)))
}

func TestCreateReporterFromSelectorWritesOutgoingSnapshot(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(6)

	from := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	stayAmt := math.NewInt(2_000_000)
	selectorAmt := math.NewInt(1_000_000)
	require.NoError(t, k.Reporters.Set(ctx, from, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "from")))
	require.NoError(t, k.Selectors.Set(ctx, from, types.NewSelection(from, 1)))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(from, 1)))
	mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
		if addr.Equals(from) {
			return stayAmt
		}
		return selectorAmt
	})

	_, err := ms.CreateReporter(ctx, &types.MsgCreateReporter{
		ReporterAddress:   selector.String(),
		CommissionRate:    types.DefaultMinCommissionRate,
		MinTokensRequired: types.DefaultMinLoya,
		Moniker:           "selector",
	})
	require.NoError(t, err)

	snap, err := k.GetDelegationsAmount(ctx, from.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.True(t, snap.Total.Equal(stayAmt))
	require.Empty(t, originsFor(snap, selector))
	require.Len(t, originsFor(snap, from), 1)
	require.Empty(t, stakeSnapshotVersions(t, k, ctx, selector.Bytes(), uint64(ctx.BlockHeight())))

	selection, err := k.Selectors.Get(ctx, selector)
	require.NoError(t, err)
	require.Equal(t, from.Bytes(), selection.Reporter)
	hasPending, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(from.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.True(t, hasPending)

	flagged, err := k.StakeRecalcFlag.Has(ctx, from.Bytes())
	require.NoError(t, err)
	require.False(t, flagged)
	flagged, err = k.StakeRecalcFlag.Has(ctx, selector.Bytes())
	require.NoError(t, err)
	require.True(t, flagged)
}

func TestSwitchReporterSameTargetWritesNothing(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(8)
	selector, from, to := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, from, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "from")))
	require.NoError(t, k.Reporters.Set(ctx, to, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "to")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(from, 1)))
	mockBondedStake(sk, func(sdk.AccAddress) math.Int { return math.NewInt(1_000_000) })

	msg := &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: to.String()}
	_, err := ms.SwitchReporter(ctx, msg)
	require.NoError(t, err)
	require.Equal(t, 1, countStakeSnapshots(t, k, ctx))
	require.NoError(t, k.FlagStakeRecalc(ctx, from))

	ctx = ctx.WithEventManager(sdk.NewEventManager())
	_, err = ms.SwitchReporter(ctx, msg)
	require.NoError(t, err)
	require.Equal(t, 1, countStakeSnapshots(t, k, ctx))
	flagged, err := k.StakeRecalcFlag.Has(ctx, from.Bytes())
	require.NoError(t, err)
	require.True(t, flagged, "same-target resend must not clear a recalc flag")
	for _, ev := range ctx.EventManager().Events() {
		require.NotEqual(t, "switched_reporter", ev.Type)
	}
	selection, err := k.Selectors.Get(ctx, selector)
	require.NoError(t, err)
	require.Equal(t, from.Bytes(), selection.Reporter)
	entry, err := k.OutgoingPendingSwitches.Get(ctx, collections.Join(from.Bytes(), selector.Bytes()))
	require.NoError(t, err)
	require.Equal(t, to.Bytes(), entry.ToReporter)
}

func TestSwitchReporterRetargetDoesNotSnapshotOutgoing(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(9)
	selector := sample.AccAddressBytes()
	from, r2, r3, r4 := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	stayAmt := math.NewInt(2_000_000)
	selectorAmt := math.NewInt(1_000_000)
	rep := func(moniker string) types.OracleReporter {
		return types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, moniker)
	}
	require.NoError(t, k.Reporters.Set(ctx, from, rep("from")))
	require.NoError(t, k.Reporters.Set(ctx, r2, rep("r2")))
	require.NoError(t, k.Reporters.Set(ctx, r3, rep("r3")))
	require.NoError(t, k.Reporters.Set(ctx, r4, rep("r4")))
	require.NoError(t, k.Selectors.Set(ctx, from, types.NewSelection(from, 1)))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(from, 1)))
	mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
		if addr.Equals(from) {
			return stayAmt
		}
		return selectorAmt
	})

	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: r2.String()})
	require.NoError(t, err)
	require.Equal(t, 1, countStakeSnapshots(t, k, ctx))
	period, err := k.ReporterPeriodData.Get(ctx, from)
	require.NoError(t, err)
	require.True(t, period.Total.Equal(stayAmt))
	_, found := selectorShareAmount(period.Selectors, selector)
	require.False(t, found)
	began, ok, err := k.LatestSelectorSwitch(ctx, selector)
	require.NoError(t, err)
	require.True(t, ok)
	pk := collections.Join(from.Bytes(), selector.Bytes())
	first, err := k.OutgoingPendingSwitches.Get(ctx, pk)
	require.NoError(t, err)

	require.NoError(t, k.StakeRecalcFlag.Remove(ctx, r2.Bytes()))
	_, err = ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: r3.String()})
	require.NoError(t, err)

	require.Equal(t, 1, countStakeSnapshots(t, k, ctx))
	snap, err := k.GetDelegationsAmount(ctx, from.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.True(t, snap.Total.Equal(stayAmt))
	require.Empty(t, originsFor(snap, selector))
	periodAfter, err := k.ReporterPeriodData.Get(ctx, from)
	require.NoError(t, err)
	require.True(t, periodAfter.Total.Equal(period.Total))
	require.True(t, periodAfter.RewardAmount.Equal(period.RewardAmount))
	require.Equal(t, period.Hash, periodAfter.Hash)
	flagged, err := k.StakeRecalcFlag.Has(ctx, from.Bytes())
	require.NoError(t, err)
	require.False(t, flagged, "retarget must not set the outgoing recalc flag")
	flagged, err = k.StakeRecalcFlag.Has(ctx, r2.Bytes())
	require.NoError(t, err)
	require.True(t, flagged, "retarget flags the previous destination")
	flagged, err = k.StakeRecalcFlag.Has(ctx, r3.Bytes())
	require.NoError(t, err)
	require.True(t, flagged, "retarget flags the new destination")
	second, err := k.OutgoingPendingSwitches.Get(ctx, pk)
	require.NoError(t, err)
	require.Equal(t, first.UnlockBlock, second.UnlockBlock)
	require.Equal(t, r3.Bytes(), second.ToReporter)
	latest, ok, err := k.LatestSelectorSwitch(ctx, selector)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, began.BeganHeight, latest.BeganHeight)
	require.Zero(t, latest.CompletedHeight)
	selection, err := k.Selectors.Get(ctx, selector)
	require.NoError(t, err)
	require.Equal(t, from.Bytes(), selection.Reporter)

	require.NoError(t, k.FlagStakeRecalc(ctx, from))
	_, err = ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: r4.String()})
	require.NoError(t, err)
	require.Equal(t, 1, countStakeSnapshots(t, k, ctx))
	flagged, err = k.StakeRecalcFlag.Has(ctx, from.Bytes())
	require.NoError(t, err)
	require.True(t, flagged, "a flag set after the first snapshot stays set across a retarget")
	snap, err = k.GetDelegationsAmount(ctx, from.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.Empty(t, originsFor(snap, selector))
}

func TestSwitchReporterMissingOutgoingRowSkipsSnapshot(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(5)
	selector, from, to := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, to, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "to")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(from, 1)))
	stored := types.DelegationsAmounts{
		Total: math.NewInt(999),
		TokenOrigins: []*types.TokenOriginInfo{{
			DelegatorAddress: selector.Bytes(),
			ValidatorAddress: sdk.ValAddress(selector).Bytes(),
			Amount:           math.NewInt(999),
		}},
	}
	oldKey := collections.Join3(from.Bytes(), uint64(4), uint64(1))
	require.NoError(t, k.StakeSnapshots.Set(ctx, oldKey, stored))
	mockBondedStake(sk, func(sdk.AccAddress) math.Int { return math.NewInt(1_000_000) })

	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: selector.String(), ReporterAddress: to.String()})
	require.NoError(t, err)
	require.Equal(t, []uint64{1}, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 4))
	require.Empty(t, stakeSnapshotVersions(t, k, ctx, from.Bytes(), uint64(ctx.BlockHeight())))
	got, err := k.StakeSnapshots.Get(ctx, oldKey)
	require.NoError(t, err)
	require.True(t, got.Total.Equal(stored.Total))
	flagged, err := k.StakeRecalcFlag.Has(ctx, from.Bytes())
	require.NoError(t, err)
	require.False(t, flagged)

	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
	_, err = k.ReporterStake(ctx, to, nil)
	require.NoError(t, err)
	selection, err := k.Selectors.Get(ctx, selector)
	require.NoError(t, err)
	require.Equal(t, to.Bytes(), selection.Reporter)
	got, err = k.StakeSnapshots.Get(ctx, oldKey)
	require.NoError(t, err)
	require.True(t, got.Total.Equal(stored.Total))
	require.Empty(t, stakeSnapshotVersions(t, k, ctx, from.Bytes(), uint64(ctx.BlockHeight())))
}

func TestSwitchReporterScheduleSnapshotReusedUntilValsetUpdate(t *testing.T) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(20)
	from, to := sample.AccAddressBytes(), sample.AccAddressBytes()
	stay, departing := sample.AccAddressBytes(), sample.AccAddressBytes()
	stayAmt := math.NewInt(250)
	departAmt := math.NewInt(1_000_000)
	require.NoError(t, k.Reporters.Set(ctx, from, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "from")))
	require.NoError(t, k.Reporters.Set(ctx, to, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "to")))
	require.NoError(t, k.Selectors.Set(ctx, stay, types.NewSelection(from, 1)))
	require.NoError(t, k.Selectors.Set(ctx, departing, types.NewSelection(from, 1)))
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, 1))
	walks := mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
		if addr.Equals(stay) {
			return stayAmt
		}
		return departAmt
	})

	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{SelectorAddress: departing.String(), ReporterAddress: to.String()})
	require.NoError(t, err)
	holdSwitchPending(t, k, ctx, from, departing, 1_000)
	snap, err := k.GetDelegationsAmount(ctx, from.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.True(t, snap.Total.Equal(stayAmt))
	require.Empty(t, originsFor(snap, departing))
	require.Len(t, originsFor(snap, stay), 1)
	flagged, err := k.StakeRecalcFlag.Has(ctx, from.Bytes())
	require.NoError(t, err)
	require.False(t, flagged)
	flagged, err = k.StakeRecalcFlag.Has(ctx, to.Bytes())
	require.NoError(t, err)
	require.True(t, flagged)
	walksAfterSchedule := *walks

	ctx = ctx.WithBlockHeight(21)
	stake, ref, err := k.ReporterStakeWithSnapshot(ctx, from)
	require.NoError(t, err)
	require.True(t, stake.Equal(stayAmt))
	require.Equal(t, uint64(20), ref.Block)
	require.Equal(t, walksAfterSchedule, *walks, "the next report reuses the schedule snapshot")
	require.Equal(t, []uint64{1}, stakeSnapshotVersions(t, k, ctx, from.Bytes(), 20))

	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, 20))
	stayAmt = math.NewInt(900)
	ctx = ctx.WithBlockHeight(22)
	stake, ref, err = k.ReporterStakeWithSnapshot(ctx, from)
	require.NoError(t, err)
	require.True(t, stake.Equal(stayAmt))
	require.Equal(t, uint64(22), ref.Block)
	require.Greater(t, *walks, walksAfterSchedule)
	latest, err := k.GetDelegationsAmount(ctx, from.Bytes(), 22)
	require.NoError(t, err)
	require.Empty(t, originsFor(latest, departing))
	previous, err := k.GetDelegationsAmount(ctx, from.Bytes(), 20)
	require.NoError(t, err)
	require.True(t, previous.Total.Equal(math.NewInt(250)))
}

func TestSwitchReporterGasAtMaxSelectors(t *testing.T) {
	one := switchReporterGas(t, 1)
	full := switchReporterGas(t, int(types.DefaultMaxSelectors))
	require.Greater(t, full, one, "walking every selector at the cap costs more than one selector")
	require.Less(t, full, uint64(100_000_000), "a switch at MaxSelectors must fit in a block")
}

func switchReporterGas(t *testing.T, selectors int) uint64 {
	t.Helper()
	k, sk, _, _, _, ms, ctx := setupMsgServer(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(3)
	from, to := sample.AccAddressBytes(), sample.AccAddressBytes()
	amount := math.NewInt(1_000_000)
	require.NoError(t, k.Reporters.Set(ctx, from, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "from")))
	require.NoError(t, k.Reporters.Set(ctx, to, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "to")))
	mockBondedStake(sk, func(sdk.AccAddress) math.Int { return amount })

	addrs := make([]sdk.AccAddress, selectors)
	for i := range addrs {
		addrs[i] = sample.AccAddressBytes()
		require.NoError(t, k.Selectors.Set(ctx, addrs[i], types.NewSelection(from, 1)))
	}

	ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	start := ctx.GasMeter().GasConsumed()
	_, err := ms.SwitchReporter(ctx, &types.MsgSwitchReporter{
		SelectorAddress: addrs[0].String(),
		ReporterAddress: to.String(),
	})
	require.NoError(t, err)
	used := ctx.GasMeter().GasConsumed() - start

	snap, err := k.GetDelegationsAmount(ctx, from.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.False(t, snap.Total.IsNil())
	require.True(t, snap.Total.Equal(amount.MulRaw(int64(selectors-1))))
	require.Empty(t, originsFor(snap, addrs[0]))
	require.Len(t, snap.TokenOrigins, selectors-1)
	return used
}

func BenchmarkCreateReporter(b *testing.B) {
	_, sk, _, _, _, ms, ctx := setupMsgServer(b)
	addr := sample.AccAddressBytes()

	ctx = ctx.WithBlockHeight(1)
	sk.On("IterateDelegatorDelegations", ctx, addr, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: addr.String(),
				ValidatorAddress: sdk.ValAddress(addr).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(addr).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}
			sk.On("GetValidator", ctx, sdk.ValAddress(addr)).Return(val, nil)
			if fn(delegation) {
				break
			}
		}
	})

	msg := &types.MsgCreateReporter{
		ReporterAddress:   addr.String(),
		CommissionRate:    types.DefaultMinCommissionRate,
		MinTokensRequired: types.DefaultMinLoya,
		Moniker:           "moniker!",
	}

	b.Run("Success_Create_Reporter", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, err := ms.CreateReporter(ctx, msg)
			require.NoError(b, err)
		}
	})
}

func BenchmarkSelectReporter(b *testing.B) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(b)
	selector, reporter := sample.AccAddressBytes(), sample.AccAddressBytes()

	require.NoError(b, k.Reporters.Set(ctx, reporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "moniker")))
	ctx = ctx.WithBlockHeight(1)
	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selector.String(),
				ValidatorAddress: sdk.ValAddress(selector).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selector).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}
			sk.On("GetValidator", ctx, sdk.ValAddress(selector)).Return(val, nil)
			if fn(delegation) {
				break
			}
		}
	})
	require.NoError(b, k.Params.Set(ctx, types.Params{MaxSelectors: 10}))

	msg := &types.MsgSelectReporter{
		SelectorAddress: selector.String(),
		ReporterAddress: reporter.String(),
	}

	b.Run("Success_Select_Reporter", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, err := ms.SelectReporter(ctx, msg)
			require.NoError(b, err)
		}
	})
}

func BenchmarkSwitchReporter(b *testing.B) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(b)
	selector, reporter, reporter2 := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()

	ctx = ctx.WithBlockTime(time.Now())
	require.NoError(b, k.Selectors.Set(ctx, selector, types.NewSelection(reporter, 1)))
	require.NoError(b, k.Reporters.Set(ctx, reporter2, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "moniker")))
	require.NoError(b, k.Params.Set(ctx, types.Params{MaxSelectors: 1}))

	ctx = ctx.WithBlockHeight(1)
	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		delegations := []stakingtypes.Delegation{
			{
				DelegatorAddress: selector.String(),
				ValidatorAddress: sdk.ValAddress(selector).String(),
				Shares:           math.LegacyNewDec(1000),
			},
		}
		for _, delegation := range delegations {
			val := stakingtypes.Validator{
				OperatorAddress: sdk.ValAddress(selector).String(),
				Status:          stakingtypes.Bonded,
				Tokens:          math.NewInt(1_000_000),
				DelegatorShares: math.LegacyNewDec(1_000),
			}
			sk.On("GetValidator", ctx, sdk.ValAddress(selector)).Return(val, nil)
			if fn(delegation) {
				break
			}
		}
	})

	msg := &types.MsgSwitchReporter{
		SelectorAddress: selector.String(),
		ReporterAddress: reporter2.String(),
	}

	b.Run("Success_Switch_Reporter", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, err := ms.SwitchReporter(ctx, msg)
			require.NoError(b, err)
		}
	})
}

func BenchmarkRemoveSelector(b *testing.B) {
	k, sk, _, _, _, ms, ctx := setupMsgServer(b)
	reporter, selector := sample.AccAddressBytes(), sample.AccAddressBytes()

	require.NoError(b, k.Reporters.Set(ctx, reporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "moniker")))
	require.NoError(b, k.Selectors.Set(ctx, selector, types.NewSelection(reporter, 1)))
	require.NoError(b, k.Params.Set(ctx, types.Params{MaxSelectors: 0}))
	sk.On("IterateDelegatorDelegations", ctx, selector, mock.Anything).Return(nil)

	msg := &types.MsgRemoveSelector{
		SelectorAddress: selector.String(),
		AnyAddress:      reporter.String(),
	}

	b.Run("Success_Remove_Selector", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, err := ms.RemoveSelector(ctx, msg)
			require.NoError(b, err)
		}
	})
}

func BenchmarkUnjailReporter(b *testing.B) {
	k, _, _, _, _, ms, ctx := setupMsgServer(b)
	addr := sample.AccAddressBytes()

	reporter := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "moniker")
	reporter.Jailed = true
	reporter.JailedUntil = ctx.BlockTime()
	require.NoError(b, k.Reporters.Set(ctx, addr, reporter))
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(time.Hour))

	msg := &types.MsgUnjailReporter{
		SignerAddress:   addr.String(),
		ReporterAddress: addr.String(),
	}

	b.Run("Success_Unjail_Reporter", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, err := ms.UnjailReporter(ctx, msg)
			require.NoError(b, err)
		}
	})
}

func BenchmarkWithdrawTip(b *testing.B) {
	k, sk, bk, _, ak, ms, ctx := setupMsgServer(b)
	selector, valAddr := sample.AccAddressBytes(), sdk.ValAddress(sample.AccAddressBytes())
	escrowPoolAddr := sample.AccAddressBytes()

	require.NoError(b, k.Selectors.Set(ctx, selector, types.NewSelection(selector, 1)))
	require.NoError(b, k.SelectorTips.Set(ctx, selector, math.LegacyNewDec(1*1e6)))
	require.NoError(b, k.Reporters.Set(ctx, selector, types.OracleReporter{CommissionRate: types.DefaultMinCommissionRate}))
	require.NoError(b, k.Report.Set(
		ctx, collections.Join([]byte("queryid"), collections.Join(selector.Bytes(), uint64(0))),
		types.DelegationsAmounts{
			TokenOrigins: []*types.TokenOriginInfo{
				{
					DelegatorAddress: selector,
					Amount:           math.OneInt(),
				},
			},
			Total: math.OneInt(),
		}))

	validator := stakingtypes.Validator{Status: stakingtypes.Bonded}
	sk.On("GetValidator", ctx, valAddr).Return(validator, nil)
	sk.On("Delegate", ctx, selector, math.NewInt(1*1e6), stakingtypes.Bonded, validator, false).Return(math.LegacyZeroDec(), nil)
	bk.On("SendCoinsFromModuleToModule", ctx, types.TipsEscrowPool, stakingtypes.BondedPoolName, sdk.NewCoins(sdk.NewCoin("loya", math.NewInt(1*1e6)))).Return(nil)
	ak.On("GetModuleAddress", types.TipsEscrowPool).Return(escrowPoolAddr)
	bk.On("DelegateCoinsFromAccountToModule", ctx, escrowPoolAddr, stakingtypes.BondedPoolName, sdk.NewCoins(sdk.NewCoin("loya", math.NewInt(1*1e6)))).Return(nil)

	msg := &types.MsgWithdrawTip{
		SelectorAddress:  selector.String(),
		ValidatorAddress: valAddr.String(),
	}

	b.Run("Success_Withdraw_Tip", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, err := ms.WithdrawTip(ctx, msg)
			require.NoError(b, err)
		}
	})
}

func BenchmarkEditReporter(b *testing.B) {
	k, _, _, _, _, ms, ctx := setupMsgServer(b)
	addr := sample.AccAddressBytes()

	reporter := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "moniker")
	require.NoError(b, k.Reporters.Set(ctx, addr, reporter))
	ctx = ctx.WithBlockTime(time.Now().Add(13 * time.Hour))

	msg := &types.MsgEditReporter{
		ReporterAddress:   addr.String(),
		CommissionRate:    reporter.CommissionRate.Add(math.LegacyMustNewDecFromStr("0.01")),
		MinTokensRequired: reporter.MinTokensRequired.Add(math.NewInt(1_000)),
		Moniker:           "caleb",
	}

	b.Run("Success_Edit_Reporter", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, err := ms.EditReporter(ctx, msg)
			require.NoError(b, err)
		}
	})
}
