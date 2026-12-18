package keeper_test

import (
	"bytes"
	"errors"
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

func TestHasMin(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	addr := sample.AccAddressBytes()

	testCases := []struct {
		name       string
		addr       sdk.AccAddress
		delegation stakingtypes.Delegation
		validator  stakingtypes.Validator
		hasmin     bool
		iterError  error
		valError   error
		err        string
		ctx        sdk.Context
	}{
		{
			name:       "bad val address",
			addr:       addr,
			delegation: stakingtypes.Delegation{DelegatorAddress: sample.AccAddress(), ValidatorAddress: "", Shares: math.LegacyZeroDec()},
			validator:  stakingtypes.Validator{DelegatorShares: math.LegacyZeroDec()},
			err:        "empty address string is not allowed",
			ctx:        ctx.WithBlockHeight(1),
		},
		{
			name:       "bad del address",
			addr:       sdk.AccAddress(""),
			delegation: stakingtypes.Delegation{},
			validator:  stakingtypes.Validator{},
			err:        "empty address string is not allowed",
			ctx:        ctx.WithBlockHeight(2),
		},
		{
			name:       "iterError",
			addr:       addr,
			delegation: stakingtypes.Delegation{},
			validator:  stakingtypes.Validator{},
			ctx:        ctx.WithBlockHeight(3),
			iterError:  errors.New("iter error"),
			err:        "iter error",
		},
		{
			name:       "Getvalidator error",
			addr:       addr,
			delegation: stakingtypes.Delegation{ValidatorAddress: sdk.ValAddress(addr).String()},
			validator:  stakingtypes.Validator{},
			valError:   errors.New("error"),
			err:        "error",
			ctx:        ctx.WithBlockHeight(4),
		},
		{
			name:       "Doesn't have Min requirement",
			addr:       addr,
			delegation: stakingtypes.Delegation{ValidatorAddress: sdk.ValAddress(addr).String(), Shares: math.LegacyOneDec()},
			validator:  stakingtypes.Validator{DelegatorShares: math.LegacyNewDec(10), Status: stakingtypes.Bonded, Tokens: math.OneInt()},
			ctx:        ctx.WithBlockHeight(5),
			hasmin:     false,
		},
		{
			name:       "Has Min requirement",
			addr:       addr,
			delegation: stakingtypes.Delegation{ValidatorAddress: sdk.ValAddress(addr).String(), Shares: math.LegacyOneDec()},
			validator:  stakingtypes.Validator{DelegatorShares: math.LegacyOneDec(), Status: stakingtypes.Bonded, Tokens: math.OneInt()},
			ctx:        ctx.WithBlockHeight(6),
			hasmin:     true,
		},
		{
			name:       "Validator not bonded",
			addr:       addr,
			delegation: stakingtypes.Delegation{ValidatorAddress: sdk.ValAddress(addr).String(), Shares: math.LegacyOneDec()},
			validator:  stakingtypes.Validator{DelegatorShares: math.LegacyOneDec(), Status: stakingtypes.Unbonded, Tokens: math.OneInt()},
			ctx:        ctx.WithBlockHeight(7),
			hasmin:     false,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Set up the expectation
			sk.On("IterateDelegatorDelegations", tc.ctx, addr, mock.AnythingOfType("func(types.Delegation) bool")).Return(tc.iterError).Run(func(args mock.Arguments) {
				fn := args.Get(2).(func(stakingtypes.Delegation) bool)
				sk.On("GetValidator", tc.ctx, sdk.ValAddress(tc.addr)).Return(tc.validator, tc.valError)
				fn(tc.delegation)
			})
			has, err := k.HasMin(tc.ctx, addr, math.OneInt())
			if err != nil {
				require.ErrorContains(t, err, tc.err)
			}
			require.Equal(t, has, tc.hasmin)
		})
	}
}

func TestReporterStake(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr, selector, noSelectorsReporterAddr, jailedReporterAddr := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter_moniker")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 2)))
	require.NoError(t, k.Reporters.Set(ctx, noSelectorsReporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter_moniker")))
	require.NoError(t, k.Reporters.Set(ctx, jailedReporterAddr, types.OracleReporter{Jailed: true}))
	validatorSet := new(mocks.ValidatorSet)
	testCases := []struct {
		name          string
		err           string
		ctx           sdk.Context
		addr          sdk.AccAddress
		stake         math.Int
		maxValidators uint32
	}{
		{
			name: "reporter not found",
			ctx:  ctx.WithBlockHeight(1),
			err:  "not found",
			addr: sample.AccAddressBytes(),
		},
		{
			name: "reporter jailed",
			ctx:  ctx.WithBlockHeight(2),
			err:  "reporter jailed",
			addr: jailedReporterAddr,
		},
		{
			name:  "reporter w/o selectors",
			ctx:   ctx.WithBlockHeight(3),
			addr:  noSelectorsReporterAddr,
			stake: math.ZeroInt(),
		},
		{
			name:          "good reporter, delegator count < max validators",
			ctx:           ctx.WithBlockHeight(4),
			addr:          reporterAddr,
			maxValidators: 3,
			stake:         math.OneInt(),
		},
		{
			name:          "good reporter, delegator count > max validators",
			ctx:           ctx.WithBlockHeight(5),
			addr:          reporterAddr,
			maxValidators: 1,
			stake:         math.OneInt(),
		},
	}
	validator := stakingtypes.Validator{OperatorAddress: sdk.ValAddress(reporterAddr).String(), DelegatorShares: math.LegacyOneDec(), Status: stakingtypes.Bonded, Tokens: math.OneInt()}
	delegation := stakingtypes.Delegation{ValidatorAddress: sdk.ValAddress(reporterAddr).String(), Shares: math.LegacyOneDec()}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Set up the expectation
			if tc.addr.Equals(reporterAddr) {
				sk.On("GetValidatorSet").Return(validatorSet)
				validatorSet.On("MaxValidators", tc.ctx).Return(tc.maxValidators, nil)
				if tc.maxValidators > 1 {
					sk.On("IterateDelegatorDelegations", tc.ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
						fn := args.Get(2).(func(stakingtypes.Delegation) bool)
						sk.On("GetValidator", tc.ctx, sdk.ValAddress(tc.addr)).Return(validator, nil)
						fn(delegation)
					})
				} else {
					validatorSet.On("IterateBondedValidatorsByPower", tc.ctx, mock.AnythingOfType("func(int64, types.ValidatorI) bool")).Return(nil).Run(func(args mock.Arguments) {
						fn := args.Get(1).(func(int64, stakingtypes.ValidatorI) bool)
						sk.On("GetDelegation", tc.ctx, selector, sdk.ValAddress(tc.addr)).Return(delegation, nil)
						fn(1, validator)
					})
					sk.On("IterateDelegatorDelegations", tc.ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
						fn := args.Get(2).(func(stakingtypes.Delegation) bool)
						sk.On("GetValidator", tc.ctx, sdk.ValAddress(tc.addr)).Return(validator, nil)
						fn(delegation)
					})
				}
			}
			stake, err := k.ReporterStake(tc.ctx, tc.addr, []byte{})
			if err != nil {
				require.ErrorContains(t, err, tc.err)
			}
			require.Equal(t, stake, tc.stake)
		})
	}
}

func TestReporterStakeSnapshotTotalIsSelectedReporterStake(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockHeight(11)

	reporterAddr := sample.AccAddressBytes()
	otherReporterAddr := sample.AccAddressBytes()
	selectorAddr := sample.AccAddressBytes()
	otherSelectorAddr := sample.AccAddressBytes()
	valAddr := sdk.ValAddress(sample.AccAddressBytes())
	selectedStake := math.NewInt(100_999_999)
	networkStake := math.NewInt(1_000_000_000)

	reporter := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")
	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, reporter))
	require.NoError(t, k.Reporters.Set(ctx, otherReporterAddr, reporter))
	require.NoError(t, k.Selectors.Set(ctx, selectorAddr, types.NewSelection(reporterAddr, 1)))
	require.NoError(t, k.Selectors.Set(ctx, otherSelectorAddr, types.NewSelection(otherReporterAddr, 1)))

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", ctx).Return(uint32(100), nil).Once()
	validatorSet.On("TotalBondedTokens", ctx).Return(networkStake, nil).Once()

	delegation := stakingtypes.Delegation{
		DelegatorAddress: selectorAddr.String(),
		ValidatorAddress: valAddr.String(),
		Shares:           selectedStake.ToLegacyDec(),
	}
	validator := stakingtypes.Validator{
		OperatorAddress: valAddr.String(),
		Status:          stakingtypes.Bonded,
		Tokens:          selectedStake,
		DelegatorShares: selectedStake.ToLegacyDec(),
	}
	sk.On("IterateDelegatorDelegations", ctx, selectorAddr, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		fn(delegation)
	}).Once()
	sk.On("GetValidator", ctx, valAddr).Return(validator, nil).Once()

	stake, ref, err := k.ReporterStakeWithSnapshot(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, selectedStake, stake)

	snapshot, err := k.StakeSnapshots.Get(ctx, collections.Join3(reporterAddr.Bytes(), ref.Block, ref.Version))
	require.NoError(t, err)
	require.Equal(t, selectedStake, snapshot.Total)
	require.Len(t, snapshot.TokenOrigins, 1)
	require.Equal(t, selectorAddr.Bytes(), snapshot.TokenOrigins[0].DelegatorAddress)

	totalReporterPower, err := k.TotalReporterPower(ctx)
	require.NoError(t, err)
	require.Equal(t, networkStake, totalReporterPower)
	require.True(t, snapshot.Total.LT(totalReporterPower), "the report snapshot is this reporter's selected stake, not network-wide reporter power")
	sk.AssertExpectations(t)
	validatorSet.AssertExpectations(t)
}

func TestCheckSelectorsDelegations(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	addr := sample.AccAddressBytes()

	testCases := []struct {
		name       string
		addr       sdk.AccAddress
		delegation stakingtypes.Delegation
		validator  stakingtypes.Validator
		iterError  error
		err        string
		ctx        sdk.Context
		amt        math.Int
		count      int64
	}{
		{
			name:       "bad val address",
			addr:       addr,
			delegation: stakingtypes.Delegation{DelegatorAddress: sample.AccAddress(), ValidatorAddress: "", Shares: math.LegacyZeroDec()},
			validator:  stakingtypes.Validator{DelegatorShares: math.LegacyZeroDec()},
			err:        "empty address string is not allowed",
			ctx:        ctx.WithBlockHeight(1),
		},
		{
			name:       "unbonded validator",
			addr:       addr,
			delegation: stakingtypes.Delegation{DelegatorAddress: addr.String(), ValidatorAddress: sdk.ValAddress(addr).String(), Shares: math.LegacyZeroDec()},
			validator:  stakingtypes.Validator{DelegatorShares: math.LegacyZeroDec(), Tokens: math.OneInt()},
			err:        "empty address string is not allowed",
			ctx:        ctx.WithBlockHeight(2),
			count:      1,
			amt:        math.ZeroInt(),
		},
		{
			name:       "bonded validator",
			addr:       addr,
			delegation: stakingtypes.Delegation{DelegatorAddress: addr.String(), ValidatorAddress: sdk.ValAddress(addr).String(), Shares: math.LegacyOneDec()},
			validator:  stakingtypes.Validator{Status: stakingtypes.Bonded, DelegatorShares: math.LegacyOneDec(), Tokens: math.OneInt()},
			err:        "empty address string is not allowed",
			ctx:        ctx.WithBlockHeight(3),
			count:      1,
			amt:        math.OneInt(),
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Set up the expectation
			sk.On("IterateDelegatorDelegations", tc.ctx, addr, mock.AnythingOfType("func(types.Delegation) bool")).Return(tc.iterError).Run(func(args mock.Arguments) {
				fn := args.Get(2).(func(stakingtypes.Delegation) bool)
				sk.On("GetValidator", tc.ctx, sdk.ValAddress(tc.addr)).Return(tc.validator, nil)
				fn(tc.delegation)
			})
			amt, count, err := k.CheckSelectorsDelegations(tc.ctx, addr)
			if err != nil {
				require.ErrorContains(t, err, tc.err)
			}
			require.Equal(t, amt, tc.amt)
			require.Equal(t, count, tc.count)
		})
	}
}

func TestTotalReporterPower(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	valSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(valSet)
	valSet.On("TotalBondedTokens", ctx).Return(math.ZeroInt(), nil)
	power, err := k.TotalReporterPower(ctx)
	require.NoError(t, err)
	require.Equal(t, power, math.ZeroInt())

	ctx = ctx.WithBlockHeight(1)
	valSet.On("TotalBondedTokens", ctx).Return(math.OneInt(), nil)
	power, err = k.TotalReporterPower(ctx)
	require.NoError(t, err)
	require.Equal(t, power, math.OneInt())
}

func TestDelegation(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)
	addr := sample.AccAddressBytes()
	require.NoError(t, k.Selectors.Set(ctx, addr, types.NewSelection(addr, 2)))
	selection, err := k.Delegation(ctx, addr)
	require.NoError(t, err)
	require.Equal(t, selection, types.NewSelection(addr, 2))
}

func TestReporter(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)
	addr := sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, addr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter_moniker")))
	reporter, err := k.Reporter(ctx, addr)
	require.NoError(t, err)
	require.Equal(t, reporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter_moniker"))
}

// Test that ReporterStake uses cached value when no recalc is needed
func TestReporterStake_CacheHit(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	ctx = ctx.WithBlockHeight(10)

	// Set up a saved versioned snapshot at block 5
	require.NoError(t, k.StakeSnapshots.Set(ctx, collections.Join3(reporterAddr.Bytes(), uint64(5), uint64(7)), types.DelegationsAmounts{
		Total: math.NewInt(1000),
		TokenOrigins: []*types.TokenOriginInfo{
			{DelegatorAddress: reporterAddr, ValidatorAddress: reporterAddr, Amount: math.NewInt(1000)},
		},
	}))

	// Set LastValSetUpdateHeight to block 3 (before cached entry at block 5)
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(3)))

	// Set up reporter (required by ReporterStake)
	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))

	// Ensure no recalc flag is set
	has, err := k.StakeRecalcFlag.Has(ctx, reporterAddr.Bytes())
	require.NoError(t, err)
	require.False(t, has)

	// Call ReporterStake - should return cached value without calling staking keeper
	stake, ref, err := k.ReporterStakeWithSnapshot(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(1000), stake)
	require.Equal(t, types.StakeSnapshotRef{Block: 5, Version: 7}, ref)
}

// A selector that starts leaving must not be counted again by a later report in the same block.
func TestReporterStake_VersionedSnapshotsInSameBlock(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockHeight(10)

	reporterAddr := sample.AccAddressBytes()
	leavingSelector := sample.AccAddressBytes()
	newReporter := sample.AccAddressBytes()
	valAddr := sdk.ValAddress(sample.AccAddressBytes())

	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(3)))
	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, reporterAddr, types.NewSelection(reporterAddr, 1)))
	require.NoError(t, k.Selectors.Set(ctx, leavingSelector, types.NewSelection(reporterAddr, 1)))

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(10), nil)
	validator := stakingtypes.Validator{
		OperatorAddress: valAddr.String(),
		DelegatorShares: math.LegacyNewDec(1500),
		Status:          stakingtypes.Bonded,
		Tokens:          math.NewInt(1500),
	}
	sk.On("GetValidator", mock.Anything, valAddr).Return(validator, nil)
	delegate := func(selector sdk.AccAddress, shares int64) {
		sk.On("IterateDelegatorDelegations", mock.Anything, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
			fn := args.Get(2).(func(stakingtypes.Delegation) bool)
			fn(stakingtypes.Delegation{ValidatorAddress: valAddr.String(), Shares: math.LegacyNewDec(shares)})
		})
	}
	delegate(reporterAddr, 1000)
	delegate(leavingSelector, 500)

	// First report counts both selectors.
	require.NoError(t, k.FlagStakeRecalc(ctx, reporterAddr))
	stake, firstRef, err := k.ReporterStakeWithSnapshot(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(1500), stake)

	// The second selector starts moving to another reporter.
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(reporterAddr.Bytes(), leavingSelector.Bytes()), types.PendingSwitchEntry{ToReporter: newReporter, UnlockBlock: 11}))
	require.NoError(t, k.FlagStakeRecalc(ctx, reporterAddr))

	// A filler report recalculates without the leaving selector and saves a newer version.
	stake, fillerRef, err := k.ReporterStakeWithSnapshot(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(1000), stake)
	require.Equal(t, firstRef.Block, fillerRef.Block)
	require.Greater(t, fillerRef.Version, firstRef.Version)

	// The next report reuses the newest snapshot and must not bring the leaving selector back.
	stake, lastRef, err := k.ReporterStakeWithSnapshot(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(1000), stake)
	require.Equal(t, fillerRef, lastRef)

	// A dispute on each report sees exactly the stake that report used.
	firstSnap, err := k.GetReportStakeSnapshot(ctx, reporterAddr, 10, firstRef)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(1500), firstSnap.Total)
	lastSnap, err := k.GetReportStakeSnapshot(ctx, reporterAddr, 10, lastRef)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(1000), lastSnap.Total)
	for _, origin := range lastSnap.TokenOrigins {
		require.NotEqual(t, leavingSelector.Bytes(), origin.DelegatorAddress)
	}

	// Looking up the stake as of a block returns the last snapshot saved in it, now and later.
	asOfBlock, err := k.GetDelegationsAmount(ctx, reporterAddr, 10)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(1000), asOfBlock.Total)
	asOfLater, err := k.GetDelegationsAmount(ctx, reporterAddr, 11)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(1000), asOfLater.Total)

	// Jailing over the last report locks only the selectors behind it.
	lastHash, firstHash := []byte("dispute-on-last-report"), []byte("dispute-on-first-report")
	require.NoError(t, k.JailReporter(ctx, reporterAddr, 600, 10, lastRef, lastHash))
	locked, err := k.SelectorDisputeLocks.Has(ctx, collections.Join(leavingSelector.Bytes(), lastHash))
	require.NoError(t, err)
	require.False(t, locked)
	locked, err = k.SelectorDisputeLocks.Has(ctx, collections.Join(reporterAddr.Bytes(), lastHash))
	require.NoError(t, err)
	require.True(t, locked)

	// Jailing over the first report still catches the selector that was behind it.
	require.NoError(t, k.JailReporter(ctx, reporterAddr, 600, 10, firstRef, firstHash))
	locked, err = k.SelectorDisputeLocks.Has(ctx, collections.Join(leavingSelector.Bytes(), firstHash))
	require.NoError(t, err)
	require.True(t, locked)
}

// Reports made before versions existed still find their stake through the old storage.
func TestGetReportStakeSnapshot_FallsBackForOldReports(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)
	reporterAddr := sample.AccAddressBytes()
	legacy := types.DelegationsAmounts{
		Total:        math.NewInt(700),
		TokenOrigins: []*types.TokenOriginInfo{{DelegatorAddress: reporterAddr, ValidatorAddress: reporterAddr, Amount: math.NewInt(700)}},
	}
	require.NoError(t, k.ReportByBlock.Set(ctx, collections.Join3(reporterAddr.Bytes(), uint64(5), []byte("old-query")), legacy))

	snap, err := k.GetReportStakeSnapshot(ctx, reporterAddr, 6, types.StakeSnapshotRef{})
	require.NoError(t, err)
	require.Equal(t, math.NewInt(700), snap.Total)

	// A versioned snapshot saved later takes over for later blocks only.
	require.NoError(t, k.StakeSnapshots.Set(ctx, collections.Join3(reporterAddr.Bytes(), uint64(8), uint64(1)), types.DelegationsAmounts{Total: math.NewInt(900)}))
	snap, err = k.GetDelegationsAmount(ctx, reporterAddr, 6)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(700), snap.Total)
	snap, err = k.GetDelegationsAmount(ctx, reporterAddr, 9)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(900), snap.Total)
}

// Test that ReporterStake recalculates when validator set updated
func TestReporterStake_RecalcOnValSetUpdate(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	ctx = ctx.WithBlockHeight(10)

	// Set up cached Report entry at block 5
	require.NoError(t, k.Report.Set(ctx, collections.Join([]byte("queryid1"), collections.Join(reporterAddr.Bytes(), uint64(5))), types.DelegationsAmounts{
		Total: math.NewInt(1000),
		TokenOrigins: []*types.TokenOriginInfo{
			{DelegatorAddress: selector, ValidatorAddress: reporterAddr, Amount: math.NewInt(1000)},
		},
	}))

	// Set LastValSetUpdateHeight to block 7 (after cached entry at block 5)
	// This should trigger recalculation
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(7)))

	// Set up reporter and selector
	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 1)))

	// Set up staking mocks for recalculation
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", ctx).Return(uint32(10), nil)

	validator := stakingtypes.Validator{
		OperatorAddress: sdk.ValAddress(reporterAddr).String(),
		DelegatorShares: math.LegacyNewDec(2000),
		Status:          stakingtypes.Bonded,
		Tokens:          math.NewInt(2000),
	}
	delegation := stakingtypes.Delegation{
		ValidatorAddress: sdk.ValAddress(reporterAddr).String(),
		Shares:           math.LegacyNewDec(2000),
	}

	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		sk.On("GetValidator", ctx, sdk.ValAddress(reporterAddr)).Return(validator, nil)
		fn(delegation)
	})

	// Call ReporterStake - should recalculate because valSetUpdateHeight > lastCalcBlock
	stake, err := k.ReporterStake(ctx, reporterAddr, []byte("queryid2"))
	require.NoError(t, err)
	require.Equal(t, math.NewInt(2000), stake) // New calculated value
}

// Test that ReporterStake recalculates when recalc flag is set
func TestReporterStake_RecalcOnFlag(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	ctx = ctx.WithBlockHeight(10)

	// Set up cached Report entry at block 5
	require.NoError(t, k.Report.Set(ctx, collections.Join([]byte("queryid1"), collections.Join(reporterAddr.Bytes(), uint64(5))), types.DelegationsAmounts{
		Total: math.NewInt(1000),
		TokenOrigins: []*types.TokenOriginInfo{
			{DelegatorAddress: selector, ValidatorAddress: reporterAddr, Amount: math.NewInt(1000)},
		},
	}))

	// Set LastValSetUpdateHeight to block 3 (before cached entry)
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(3)))

	// Set the recalc flag - this should trigger recalculation despite cache being "fresh"
	require.NoError(t, k.FlagStakeRecalc(ctx, reporterAddr))

	// Set up reporter and selector
	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 1)))

	// Set up staking mocks for recalculation
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", ctx).Return(uint32(10), nil)

	validator := stakingtypes.Validator{
		OperatorAddress: sdk.ValAddress(reporterAddr).String(),
		DelegatorShares: math.LegacyNewDec(3000),
		Status:          stakingtypes.Bonded,
		Tokens:          math.NewInt(3000),
	}
	delegation := stakingtypes.Delegation{
		ValidatorAddress: sdk.ValAddress(reporterAddr).String(),
		Shares:           math.LegacyNewDec(3000),
	}

	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		sk.On("GetValidator", ctx, sdk.ValAddress(reporterAddr)).Return(validator, nil)
		fn(delegation)
	})

	// Call ReporterStake - should recalculate because flag is set
	stake, err := k.ReporterStake(ctx, reporterAddr, []byte("queryid2"))
	require.NoError(t, err)
	require.Equal(t, math.NewInt(3000), stake)

	// Flag should be cleared after recalculation
	has, err := k.StakeRecalcFlag.Has(ctx, reporterAddr.Bytes())
	require.NoError(t, err)
	require.False(t, has)
}

// Test first-time reporter (no cached data) triggers recalculation
func TestReporterStake_FirstTimeReporter(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	ctx = ctx.WithBlockHeight(10)

	// No Report entry exists for this reporter
	// Set LastValSetUpdateHeight
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(5)))

	// Set up reporter and selector
	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 1)))

	// Set up staking mocks
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", ctx).Return(uint32(10), nil)

	validator := stakingtypes.Validator{
		OperatorAddress: sdk.ValAddress(reporterAddr).String(),
		DelegatorShares: math.LegacyNewDec(5000),
		Status:          stakingtypes.Bonded,
		Tokens:          math.NewInt(5000),
	}
	delegation := stakingtypes.Delegation{
		ValidatorAddress: sdk.ValAddress(reporterAddr).String(),
		Shares:           math.LegacyNewDec(5000),
	}

	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		sk.On("GetValidator", ctx, sdk.ValAddress(reporterAddr)).Return(validator, nil)
		fn(delegation)
	})

	// Call ReporterStake - should calculate fresh since no prior data exists
	stake, err := k.ReporterStake(ctx, reporterAddr, []byte("queryid1"))
	require.NoError(t, err)
	require.Equal(t, math.NewInt(5000), stake)
}

// Test that RecalcAtTime triggers recalculation when lock expires
func TestReporterStake_RecalcOnLockExpiry(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	now := time.Now()
	ctx = ctx.WithBlockHeight(10).WithBlockTime(now)

	// Set up cached Report entry at block 5
	require.NoError(t, k.Report.Set(ctx, collections.Join([]byte("queryid1"), collections.Join(reporterAddr.Bytes(), uint64(5))), types.DelegationsAmounts{
		Total: math.NewInt(1000),
		TokenOrigins: []*types.TokenOriginInfo{
			{DelegatorAddress: selector, ValidatorAddress: reporterAddr, Amount: math.NewInt(1000)},
		},
	}))

	// Set LastValSetUpdateHeight before cached entry (no valset trigger)
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(3)))

	// No recalc flag set

	// Set RecalcAtTime to a past time (lock already expired)
	pastLockExpiry := now.Add(-1 * time.Hour).Unix()
	require.NoError(t, k.RecalcAtTime.Set(ctx, reporterAddr.Bytes(), pastLockExpiry))

	// Set up reporter and selector (selector is NOT locked — lock already expired)
	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 1)))

	// Set up staking mocks for recalculation
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", ctx).Return(uint32(10), nil)

	validator := stakingtypes.Validator{
		OperatorAddress: sdk.ValAddress(reporterAddr).String(),
		DelegatorShares: math.LegacyNewDec(2000),
		Status:          stakingtypes.Bonded,
		Tokens:          math.NewInt(2000),
	}
	delegation := stakingtypes.Delegation{
		ValidatorAddress: sdk.ValAddress(reporterAddr).String(),
		Shares:           math.LegacyNewDec(2000),
	}

	sk.On("IterateDelegatorDelegations", ctx, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		sk.On("GetValidator", ctx, sdk.ValAddress(reporterAddr)).Return(validator, nil)
		fn(delegation)
	})

	// Call ReporterStake — should recalculate because RecalcAtTime expired
	stake, err := k.ReporterStake(ctx, reporterAddr, []byte("queryid2"))
	require.NoError(t, err)
	require.Equal(t, math.NewInt(2000), stake)

	// RecalcAtTime should be cleaned up (no locked selectors)
	_, err = k.RecalcAtTime.Get(ctx, reporterAddr.Bytes())
	require.Error(t, err, "RecalcAtTime should be removed after recalc with no locked selectors")
}

// Test that GetReporterStake sets RecalcAtTime to next lock expiry when locked selectors remain
func TestReporterStake_RecalcAtTimeUpdatedToNextLock(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selectorA := sample.AccAddressBytes() // unlocked
	selectorB := sample.AccAddressBytes() // still locked
	now := time.Now()
	ctx = ctx.WithBlockHeight(10).WithBlockTime(now)

	// Set up reporter
	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))

	// Selector A: unlocked (LockedUntilTime in the past)
	selectionA := types.NewSelection(reporterAddr, 1)
	selectionA.LockedUntilTime = now.Add(-1 * time.Hour)
	require.NoError(t, k.Selectors.Set(ctx, selectorA, selectionA))

	// Selector B: still locked (LockedUntilTime in the future)
	futureLock := now.Add(20 * 24 * time.Hour)
	selectionB := types.NewSelection(reporterAddr, 1)
	selectionB.LockedUntilTime = futureLock
	require.NoError(t, k.Selectors.Set(ctx, selectorB, selectionB))

	// Set up staking mocks for selector A (selector B is skipped because locked)
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", ctx).Return(uint32(10), nil)

	validator := stakingtypes.Validator{
		OperatorAddress: sdk.ValAddress(reporterAddr).String(),
		DelegatorShares: math.LegacyNewDec(1000),
		Status:          stakingtypes.Bonded,
		Tokens:          math.NewInt(1000),
	}
	delegation := stakingtypes.Delegation{
		ValidatorAddress: sdk.ValAddress(reporterAddr).String(),
		Shares:           math.LegacyNewDec(1000),
	}

	sk.On("IterateDelegatorDelegations", ctx, selectorA, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		sk.On("GetValidator", ctx, sdk.ValAddress(reporterAddr)).Return(validator, nil)
		fn(delegation)
	})

	// Call GetReporterStake directly
	totalTokens, _, _, _, err := k.GetReporterStake(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(1000), totalTokens) // only selector A's stake

	// RecalcAtTime should be set to selector B's lock expiry
	recalcAt, err := k.RecalcAtTime.Get(ctx, reporterAddr.Bytes())
	require.NoError(t, err)
	require.Equal(t, futureLock.Unix(), recalcAt)
}

// Regression test: PruneOldReports must keep at least one snapshot per
// reporter so that dispute voting can always look up historical power,
// even for reporters who haven't submitted a new value recently.
func TestPruneOldReports_KeepsLastSnapshotPerReporter(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	now := time.Now()
	ctx = ctx.WithBlockTime(now).WithBlockHeight(500)

	// Reporter has only old entries (all below cutoff)
	require.NoError(t, k.Report.Set(ctx,
		collections.Join([]byte("q1"), collections.Join(reporterAddr.Bytes(), uint64(50))),
		types.DelegationsAmounts{Total: math.NewInt(5000)}))
	require.NoError(t, k.Report.Set(ctx,
		collections.Join([]byte("q2"), collections.Join(reporterAddr.Bytes(), uint64(100))),
		types.DelegationsAmounts{Total: math.NewInt(5000)}))

	oracleKeeper := new(mocks.OracleKeeper)
	oracleKeeper.On("GetBlockHeightFromTimestamp", mock.Anything, mock.Anything).Return(uint64(200), nil)
	k.SetOracleKeeper(oracleKeeper)

	// Prune — both entries are below cutoff (200)
	require.NoError(t, k.PruneOldReports(ctx, 100))

	// Block 50 entry should be deleted (older)
	_, err := k.Report.Get(ctx, collections.Join([]byte("q1"), collections.Join(reporterAddr.Bytes(), uint64(50))))
	require.Error(t, err, "older entry should be pruned")

	// Block 100 entry should be kept (most recent, and no newer entries exist)
	_, err = k.Report.Get(ctx, collections.Join([]byte("q2"), collections.Join(reporterAddr.Bytes(), uint64(100))))
	require.NoError(t, err, "most recent entry must be kept when no newer snapshots exist")

	// Dispute voting should still find this reporter's power
	rep, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 500)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(5000), rep.Total,
		"dispute voting must find nonzero power from the surviving snapshot")
}

// Test that collections.Map.Remove is a no-op when key doesn't exist (no error returned)
func TestCollectionsRemoveNonExistentKey(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)
	nonExistentAddr := sample.AccAddressBytes()

	// Remove from RecalcAtTime when key was never set — should not error
	err := k.RecalcAtTime.Remove(ctx, nonExistentAddr.Bytes())
	require.NoError(t, err)

	// Remove from StakeRecalcFlag when key was never set — should not error
	err = k.StakeRecalcFlag.Remove(ctx, nonExistentAddr.Bytes())
	require.NoError(t, err)
}

func bondedDelegation(selector sdk.AccAddress, val sdk.ValAddress, amount math.Int) (stakingtypes.Delegation, stakingtypes.Validator) {
	return stakingtypes.Delegation{
			DelegatorAddress: selector.String(),
			ValidatorAddress: val.String(),
			Shares:           amount.ToLegacyDec(),
		}, stakingtypes.Validator{
			OperatorAddress: val.String(),
			Status:          stakingtypes.Bonded,
			Tokens:          amount,
			DelegatorShares: amount.ToLegacyDec(),
		}
}

func countStakeSnapshots(t *testing.T, k keeper.Keeper, ctx sdk.Context) int {
	t.Helper()
	n := 0
	err := k.StakeSnapshots.Walk(ctx, nil, func(collections.Triple[[]byte, uint64, uint64], types.DelegationsAmounts) (bool, error) {
		n++
		return false, nil
	})
	require.NoError(t, err)
	return n
}

// TestReporterStakeValidatorMoveUpdatesDisputeSnapshot keeps the reward-period
// hash when selector totals are unchanged, and still stores the validator that
// holds the stake so a later slash does not look up the old one.
func TestReporterStakeValidatorMoveUpdatesDisputeSnapshot(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	valA := sdk.ValAddress(sample.AccAddressBytes())
	valB := sdk.ValAddress(sample.AccAddressBytes())
	amount := math.NewInt(1000)
	queryA := []byte("query-a")
	queryB := []byte("query-b")
	queryC := []byte("query-c")

	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 1)))

	delA, validatorA := bondedDelegation(selector, valA, amount)
	delB, validatorB := bondedDelegation(selector, valB, amount)

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("GetValidator", mock.Anything, valA).Return(validatorA, nil)
	sk.On("GetValidator", mock.Anything, valB).Return(validatorB, nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		switch args.Get(0).(sdk.Context).BlockHeight() {
		case 20, 30:
			fn(delB)
		default:
			fn(delA)
		}
	})

	ctx10 := ctx.WithBlockHeight(10)
	stake, err := k.ReporterStake(ctx10, reporterAddr, queryA)
	require.NoError(t, err)
	require.Equal(t, amount, stake)

	period, err := k.ReporterPeriodData.Get(ctx, reporterAddr)
	require.NoError(t, err)
	hashBefore := append([]byte(nil), period.Hash...)
	period.RewardAmount = math.LegacyNewDec(25)
	require.NoError(t, k.ReporterPeriodData.Set(ctx, reporterAddr, period))
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(1)))

	require.NoError(t, k.FlagStakeRecalc(ctx, reporterAddr))
	ctx20 := ctx.WithBlockHeight(20)
	stake, err = k.ReporterStake(ctx20, reporterAddr, queryB)
	require.NoError(t, err)
	require.Equal(t, amount, stake)

	period, err = k.ReporterPeriodData.Get(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, hashBefore, period.Hash)
	require.True(t, period.RewardAmount.Equal(math.LegacyNewDec(25)), "an unchanged selector total must not queue a new reward period")
	queued, err := k.DistributionQueue.Has(ctx, 0)
	require.NoError(t, err)
	require.False(t, queued)

	moved, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 20)
	require.NoError(t, err)
	require.Equal(t, amount, moved.Total)
	require.Len(t, moved.TokenOrigins, 1)
	require.Equal(t, valB.Bytes(), moved.TokenOrigins[0].ValidatorAddress)

	original, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 10)
	require.NoError(t, err)
	require.Equal(t, valA.Bytes(), original.TokenOrigins[0].ValidatorAddress)

	rowsAfterMove := countStakeSnapshots(t, k, ctx)
	require.Equal(t, 2, rowsAfterMove)

	require.NoError(t, k.FlagStakeRecalc(ctx, reporterAddr))
	ctx30 := ctx.WithBlockHeight(30)
	stake, err = k.ReporterStake(ctx30, reporterAddr, queryC)
	require.NoError(t, err)
	require.Equal(t, amount, stake)
	require.Equal(t, rowsAfterMove, countStakeSnapshots(t, k, ctx), "the same origin multiset must not write another snapshot")
	stillB, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 30)
	require.NoError(t, err)
	require.Equal(t, valB.Bytes(), stillB.TokenOrigins[0].ValidatorAddress)
}

// A move within one block saves a newer snapshot, and the earlier report keeps its own.
func TestReporterStakeSameHeightMoveSavesNewerSnapshot(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockHeight(15)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	valA := sdk.ValAddress(sample.AccAddressBytes())
	valB := sdk.ValAddress(sample.AccAddressBytes())
	amount := math.NewInt(1000)

	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 1)))

	delA, validatorA := bondedDelegation(selector, valA, amount)
	delB, validatorB := bondedDelegation(selector, valB, amount)
	call := 0

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("GetValidator", mock.Anything, valA).Return(validatorA, nil)
	sk.On("GetValidator", mock.Anything, valB).Return(validatorB, nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		call++
		if call == 1 {
			fn(delA)
			return
		}
		fn(delB)
	})

	stake, firstRef, err := k.ReporterStakeWithSnapshot(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, amount, stake)

	period, err := k.ReporterPeriodData.Get(ctx, reporterAddr)
	require.NoError(t, err)
	hashBefore := append([]byte(nil), period.Hash...)
	period.RewardAmount = math.LegacyNewDec(25)
	require.NoError(t, k.ReporterPeriodData.Set(ctx, reporterAddr, period))
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(1)))

	require.NoError(t, k.FlagStakeRecalc(ctx, reporterAddr))
	stake, movedRef, err := k.ReporterStakeWithSnapshot(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, amount, stake)

	period, err = k.ReporterPeriodData.Get(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, hashBefore, period.Hash)
	require.True(t, period.RewardAmount.Equal(math.LegacyNewDec(25)))
	queued, err := k.DistributionQueue.Has(ctx, 0)
	require.NoError(t, err)
	require.False(t, queued)

	// Both snapshots are in this block, and the newer one comes after the older one.
	require.Equal(t, firstRef.Block, movedRef.Block)
	require.Greater(t, movedRef.Version, firstRef.Version)
	require.Equal(t, 2, countStakeSnapshots(t, k, ctx))

	// The earlier report still points at validator A, the later one at B.
	first, err := k.GetReportStakeSnapshot(ctx, reporterAddr, 15, firstRef)
	require.NoError(t, err)
	require.Equal(t, valA.Bytes(), first.TokenOrigins[0].ValidatorAddress)
	moved, err := k.GetReportStakeSnapshot(ctx, reporterAddr, 15, movedRef)
	require.NoError(t, err)
	require.Equal(t, valB.Bytes(), moved.TokenOrigins[0].ValidatorAddress)

	// Looking up the block returns the newest snapshot.
	loaded, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 15)
	require.NoError(t, err)
	require.Equal(t, valB.Bytes(), loaded.TokenOrigins[0].ValidatorAddress)

	// Recalculating again with the same stake saves nothing new.
	require.NoError(t, k.FlagStakeRecalc(ctx, reporterAddr))
	stake, againRef, err := k.ReporterStakeWithSnapshot(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, amount, stake)
	require.Equal(t, movedRef, againRef)
	require.Equal(t, 2, countStakeSnapshots(t, k, ctx))
}

// TestReporterStakeOriginOrderDoesNotWriteSnapshot treats a reordering of the
// same delegator, validator, and amount triples as unchanged.
func TestReporterStakeOriginOrderDoesNotWriteSnapshot(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	valA := sdk.ValAddress(sample.AccAddressBytes())
	valB := sdk.ValAddress(sample.AccAddressBytes())
	amountA := math.NewInt(400)
	amountB := math.NewInt(600)

	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 2)))

	delA, validatorA := bondedDelegation(selector, valA, amountA)
	delB, validatorB := bondedDelegation(selector, valB, amountB)

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("GetValidator", mock.Anything, valA).Return(validatorA, nil)
	sk.On("GetValidator", mock.Anything, valB).Return(validatorB, nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		fn(delA)
		fn(delB)
	})

	ctx10 := ctx.WithBlockHeight(10)
	stake, ref, err := k.ReporterStakeWithSnapshot(ctx10, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, amountA.Add(amountB), stake)

	key := collections.Join3(reporterAddr.Bytes(), ref.Block, ref.Version)
	stored, err := k.StakeSnapshots.Get(ctx, key)
	require.NoError(t, err)
	require.Len(t, stored.TokenOrigins, 2)
	stored.TokenOrigins[0], stored.TokenOrigins[1] = stored.TokenOrigins[1], stored.TokenOrigins[0]
	require.NoError(t, k.StakeSnapshots.Set(ctx, key, stored))

	period, err := k.ReporterPeriodData.Get(ctx, reporterAddr)
	require.NoError(t, err)
	hashBefore := append([]byte(nil), period.Hash...)
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(1)))
	require.NoError(t, k.FlagStakeRecalc(ctx, reporterAddr))

	ctx20 := ctx.WithBlockHeight(20)
	stake, err = k.ReporterStake(ctx20, reporterAddr, []byte("ordered-origins-again"))
	require.NoError(t, err)
	require.Equal(t, amountA.Add(amountB), stake)

	period, err = k.ReporterPeriodData.Get(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, hashBefore, period.Hash)
	require.Equal(t, 1, countStakeSnapshots(t, k, ctx))

	loaded, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 20)
	require.NoError(t, err)
	require.Equal(t, stored.TokenOrigins[0].ValidatorAddress, loaded.TokenOrigins[0].ValidatorAddress)
	require.Equal(t, stored.TokenOrigins[1].ValidatorAddress, loaded.TokenOrigins[1].ValidatorAddress)
}

// TestReporterStakeValidatorMoveSlashUsesNewOrigin slashes the validator that
// holds the stake after a same-total move, and leaves the earlier snapshot on A.
func TestReporterStakeValidatorMoveSlashUsesNewOrigin(t *testing.T) {
	k, sk, bk, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	valA := sdk.ValAddress(sample.AccAddressBytes())
	valB := sdk.ValAddress(sample.AccAddressBytes())
	amount := math.NewInt(1000)
	queryA := []byte("query-a")
	hashID := []byte("slash-moved")

	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 1)))

	delA, validatorA := bondedDelegation(selector, valA, amount)
	delB, validatorB := bondedDelegation(selector, valB, amount)

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("GetValidator", mock.Anything, valA).Return(validatorA, nil)
	sk.On("GetValidator", mock.Anything, valB).Return(validatorB, nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		if args.Get(0).(sdk.Context).BlockHeight() == 20 {
			fn(delB)
			return
		}
		fn(delA)
	})

	ctx10 := ctx.WithBlockHeight(10)
	stake, err := k.ReporterStake(ctx10, reporterAddr, queryA)
	require.NoError(t, err)
	require.Equal(t, amount, stake)

	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(1)))
	require.NoError(t, k.FlagStakeRecalc(ctx, reporterAddr))

	ctx20 := ctx.WithBlockHeight(20)
	stake, movedRef, err := k.ReporterStakeWithSnapshot(ctx20, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, amount, stake)

	sharesB, err := validatorB.SharesFromTokens(amount)
	require.NoError(t, err)
	sk.On("GetDelegation", ctx20, selector, valB).Return(delB, nil)
	sk.On("Unbond", ctx20, selector, valB, sharesB).Return(amount, nil)
	bk.On("SendCoinsFromModuleToModule", ctx20, stakingtypes.BondedPoolName, "dispute", sdk.NewCoins(sdk.NewCoin("loya", amount))).Return(nil)

	require.NoError(t, k.EscrowReporterStake(ctx20, reporterAddr, 1, 20, amount, movedRef, hashID))

	sk.AssertCalled(t, "Unbond", ctx20, selector, valB, sharesB)
	sk.AssertNotCalled(t, "Unbond", mock.Anything, selector, valA, mock.Anything)
	bk.AssertCalled(t, "SendCoinsFromModuleToModule", ctx20, stakingtypes.BondedPoolName, "dispute", sdk.NewCoins(sdk.NewCoin("loya", amount)))
	bk.AssertNumberOfCalls(t, "SendCoinsFromModuleToModule", 1)

	stored, err := k.DisputedDelegationAmounts.Get(ctx, hashID)
	require.NoError(t, err)
	require.Equal(t, amount, stored.Total)
	require.Len(t, stored.TokenOrigins, 1)
	require.Equal(t, valB.Bytes(), stored.TokenOrigins[0].ValidatorAddress)
	require.Equal(t, amount, stored.TokenOrigins[0].Amount)

	original, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 10)
	require.NoError(t, err)
	require.Equal(t, valA.Bytes(), original.TokenOrigins[0].ValidatorAddress)
}

// TestReporterStakeHookMovesSameTotal flags the reporter through the delegation
// hook, then stores validator B without changing the reward-period hash.
func TestReporterStakeHookMovesSameTotal(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	valA := sdk.ValAddress(sample.AccAddressBytes())
	valB := sdk.ValAddress(sample.AccAddressBytes())
	amount := math.NewInt(1000)

	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 1)))

	delA, validatorA := bondedDelegation(selector, valA, amount)
	delB, validatorB := bondedDelegation(selector, valB, amount)

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("GetValidator", mock.Anything, valA).Return(validatorA, nil)
	sk.On("GetValidator", mock.Anything, valB).Return(validatorB, nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		if args.Get(0).(sdk.Context).BlockHeight() == 20 {
			fn(delB)
			return
		}
		fn(delA)
	})

	ctx10 := ctx.WithBlockHeight(10)
	stake, err := k.ReporterStake(ctx10, reporterAddr, []byte("query-a"))
	require.NoError(t, err)
	require.Equal(t, amount, stake)

	period, err := k.ReporterPeriodData.Get(ctx, reporterAddr)
	require.NoError(t, err)
	hashBefore := append([]byte(nil), period.Hash...)
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(1)))
	_, err = k.RecalcAtTime.Get(ctx, reporterAddr.Bytes())
	require.Error(t, err)

	ctx20 := ctx.WithBlockHeight(20)
	require.NoError(t, k.Hooks().AfterDelegationModified(ctx20, selector, valB))
	flagged, err := k.StakeRecalcFlag.Has(ctx, reporterAddr.Bytes())
	require.NoError(t, err)
	require.True(t, flagged)

	stake, err = k.ReporterStake(ctx20, reporterAddr, []byte("query-b"))
	require.NoError(t, err)
	require.Equal(t, amount, stake)

	flagged, err = k.StakeRecalcFlag.Has(ctx, reporterAddr.Bytes())
	require.NoError(t, err)
	require.False(t, flagged, "the delegation hook's flag is what caused the recalculation")

	period, err = k.ReporterPeriodData.Get(ctx, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, hashBefore, period.Hash)

	moved, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 20)
	require.NoError(t, err)
	require.Equal(t, valB.Bytes(), moved.TokenOrigins[0].ValidatorAddress)
}

// TestReporterStakeOneOfTwoSelectorsMoved keeps both origins when only the
// first selector changes validator and the selector totals stay the same.
func TestReporterStakeOneOfTwoSelectorsMoved(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector1 := sample.AccAddressBytes()
	selector2 := sample.AccAddressBytes()
	valA := sdk.ValAddress(sample.AccAddressBytes())
	valB := sdk.ValAddress(sample.AccAddressBytes())
	valC := sdk.ValAddress(sample.AccAddressBytes())
	amount1 := math.NewInt(400)
	amount2 := math.NewInt(600)

	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector1, types.NewSelection(reporterAddr, 1)))
	require.NoError(t, k.Selectors.Set(ctx, selector2, types.NewSelection(reporterAddr, 1)))

	del1A, validatorA := bondedDelegation(selector1, valA, amount1)
	del1B, validatorB := bondedDelegation(selector1, valB, amount1)
	del2, validatorC := bondedDelegation(selector2, valC, amount2)

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("GetValidator", mock.Anything, valA).Return(validatorA, nil)
	sk.On("GetValidator", mock.Anything, valB).Return(validatorB, nil)
	sk.On("GetValidator", mock.Anything, valC).Return(validatorC, nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, selector1, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		if args.Get(0).(sdk.Context).BlockHeight() == 20 {
			fn(del1B)
			return
		}
		fn(del1A)
	})
	sk.On("IterateDelegatorDelegations", mock.Anything, selector2, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		fn(del2)
	})

	ctx10 := ctx.WithBlockHeight(10)
	stake, err := k.ReporterStake(ctx10, reporterAddr, []byte("two-selectors"))
	require.NoError(t, err)
	require.Equal(t, amount1.Add(amount2), stake)

	period, err := k.ReporterPeriodData.Get(ctx, reporterAddr)
	require.NoError(t, err)
	period.RewardAmount = math.LegacyNewDec(25)
	require.NoError(t, k.ReporterPeriodData.Set(ctx, reporterAddr, period))
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(1)))
	require.NoError(t, k.FlagStakeRecalc(ctx, reporterAddr))

	ctx20 := ctx.WithBlockHeight(20)
	stake, err = k.ReporterStake(ctx20, reporterAddr, []byte("two-selectors-moved"))
	require.NoError(t, err)
	require.Equal(t, amount1.Add(amount2), stake)

	period, err = k.ReporterPeriodData.Get(ctx, reporterAddr)
	require.NoError(t, err)
	require.True(t, period.RewardAmount.Equal(math.LegacyNewDec(25)))
	queued, err := k.DistributionQueue.Has(ctx, 0)
	require.NoError(t, err)
	require.False(t, queued)

	moved, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 20)
	require.NoError(t, err)
	require.Len(t, moved.TokenOrigins, 2)
	require.True(t, hasOrigin(moved.TokenOrigins, selector1, valB, amount1), "moved origin must be validator B")
	require.True(t, hasOrigin(moved.TokenOrigins, selector2, valC, amount2), "unmoved origin must stay in the snapshot")
}

func hasOrigin(origins []*types.TokenOriginInfo, del sdk.AccAddress, val sdk.ValAddress, amount math.Int) bool {
	for _, origin := range origins {
		if origin == nil {
			continue
		}
		if sdk.AccAddress(origin.DelegatorAddress).Equals(del) &&
			sdk.ValAddress(origin.ValidatorAddress).Equals(val) &&
			origin.Amount.Equal(amount) {
			return true
		}
	}
	return false
}

// A reporter whose only snapshot is in the oldest storage gets a numbered one, and the old one stays for its block.
func TestReporterStakeLegacyReportRecalcSavesVersionedSnapshot(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	valA := sdk.ValAddress(sample.AccAddressBytes())
	valB := sdk.ValAddress(sample.AccAddressBytes())
	amount := math.NewInt(1000)
	legacyQuery := []byte("legacy-query")

	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 1)))
	require.NoError(t, k.Report.Set(ctx, collections.Join(legacyQuery, collections.Join(reporterAddr.Bytes(), uint64(10))), types.DelegationsAmounts{
		TokenOrigins: []*types.TokenOriginInfo{{
			DelegatorAddress: selector.Bytes(),
			ValidatorAddress: valA.Bytes(),
			Amount:           amount,
		}},
		Total: amount,
	}))
	require.Equal(t, 0, countStakeSnapshots(t, k, ctx))

	delB, validatorB := bondedDelegation(selector, valB, amount)

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("GetValidator", mock.Anything, valB).Return(validatorB, nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		fn(delB)
	})

	ctx20 := ctx.WithBlockHeight(20)
	stake, ref, err := k.ReporterStakeWithSnapshot(ctx20, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, amount, stake)

	fromNew, err := k.StakeSnapshots.Get(ctx, collections.Join3(reporterAddr.Bytes(), ref.Block, ref.Version))
	require.NoError(t, err)
	require.Equal(t, valB.Bytes(), fromNew.TokenOrigins[0].ValidatorAddress)
	loaded, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 20)
	require.NoError(t, err)
	require.Equal(t, valB.Bytes(), loaded.TokenOrigins[0].ValidatorAddress)
	require.Equal(t, 1, countStakeSnapshots(t, k, ctx))

	legacy, err := k.Report.Get(ctx, collections.Join(legacyQuery, collections.Join(reporterAddr.Bytes(), uint64(10))))
	require.NoError(t, err)
	require.Equal(t, valA.Bytes(), legacy.TokenOrigins[0].ValidatorAddress)
	oldLoaded, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), 10)
	require.NoError(t, err)
	require.Equal(t, valA.Bytes(), oldLoaded.TokenOrigins[0].ValidatorAddress)

	ctx30 := ctx.WithBlockHeight(30)
	stake, againRef, err := k.ReporterStakeWithSnapshot(ctx30, reporterAddr)
	require.NoError(t, err)
	require.Equal(t, amount, stake)
	require.Equal(t, ref, againRef)
	require.Equal(t, 1, countStakeSnapshots(t, k, ctx))
}

// TestReporterStakeCacheHitIgnoresSameTotalMove returns the cached validator
// when nothing has flagged a recalculation, even if live stake sits on B.
func TestReporterStakeCacheHitIgnoresSameTotalMove(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)

	reporterAddr := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	valA := sdk.ValAddress(sample.AccAddressBytes())
	valB := sdk.ValAddress(sample.AccAddressBytes())
	amount := math.NewInt(1000)
	ctx = ctx.WithBlockHeight(20)

	require.NoError(t, k.Reporters.Set(ctx, reporterAddr, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporterAddr, 1)))
	require.NoError(t, k.StakeSnapshots.Set(ctx, collections.Join3(reporterAddr.Bytes(), uint64(10), uint64(1)), types.DelegationsAmounts{
		TokenOrigins: []*types.TokenOriginInfo{{
			DelegatorAddress: selector.Bytes(),
			ValidatorAddress: valA.Bytes(),
			Amount:           amount,
		}},
		Total: amount,
	}))
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(3)))
	flagged, err := k.StakeRecalcFlag.Has(ctx, reporterAddr.Bytes())
	require.NoError(t, err)
	require.False(t, flagged)
	_, err = k.RecalcAtTime.Get(ctx, reporterAddr.Bytes())
	require.Error(t, err)

	delB, validatorB := bondedDelegation(selector, valB, amount)
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("GetValidator", mock.Anything, valB).Return(validatorB, nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		fn(delB)
	})

	rowsBefore := countStakeSnapshots(t, k, ctx)
	require.Equal(t, 1, rowsBefore)

	stake, err := k.ReporterStake(ctx, reporterAddr, []byte("cache-hit"))
	require.NoError(t, err)
	require.Equal(t, amount, stake)

	loaded, err := k.GetDelegationsAmount(ctx, reporterAddr.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.Equal(t, valA.Bytes(), loaded.TokenOrigins[0].ValidatorAddress)
	require.Equal(t, rowsBefore, countStakeSnapshots(t, k, ctx))
	sk.AssertNotCalled(t, "IterateDelegatorDelegations", mock.Anything, selector, mock.Anything)
}

func originsFor(snap types.DelegationsAmounts, selector sdk.AccAddress) []*types.TokenOriginInfo {
	var got []*types.TokenOriginInfo
	for _, origin := range snap.TokenOrigins {
		if origin != nil && bytes.Equal(origin.DelegatorAddress, selector.Bytes()) {
			got = append(got, origin)
		}
	}
	return got
}

// TestSnapshotReporterStakeNow writes the current walk, not a subtraction from
// the previous snapshot, and leaves that older row in place.
func TestSnapshotReporterStakeNow(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	now := time.Now().UTC().Truncate(time.Second)
	ctx = ctx.WithBlockTime(now).WithBlockHeight(20)

	reporter := sample.AccAddressBytes()
	stay := sample.AccAddressBytes()
	departing := sample.AccAddressBytes()
	locked := sample.AccAddressBytes()
	destination := sample.AccAddressBytes()
	valStay := sdk.ValAddress(sample.AccAddressBytes())
	valDep1 := sdk.ValAddress(sample.AccAddressBytes())
	valDep2 := sdk.ValAddress(sample.AccAddressBytes())
	staleStay := math.NewInt(100)
	currentStay := math.NewInt(250)
	dep1 := math.NewInt(400)
	dep2 := math.NewInt(500)
	oldTotal := staleStay.Add(dep1).Add(dep2)
	futureLock := now.Add(2 * time.Hour)
	oldReward := math.LegacyNewDec(40)

	require.NoError(t, k.Reporters.Set(ctx, reporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	staySel := types.NewSelection(reporter, 1)
	staySel.DisputeLockedUntil = now.Add(-time.Hour)
	require.NoError(t, k.Selectors.Set(ctx, stay, staySel))
	require.NoError(t, k.Selectors.Set(ctx, departing, types.NewSelection(reporter, 2)))
	lockedSel := types.NewSelection(reporter, 1)
	lockedSel.LockedUntilTime = futureLock
	require.NoError(t, k.Selectors.Set(ctx, locked, lockedSel))
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(reporter.Bytes(), departing.Bytes()), types.PendingSwitchEntry{
		ToReporter:  destination.Bytes(),
		UnlockBlock: 1000,
	}))

	oldKey := collections.Join3(reporter.Bytes(), uint64(5), uint64(1))
	oldSnap := types.DelegationsAmounts{
		Total: oldTotal,
		TokenOrigins: []*types.TokenOriginInfo{
			{DelegatorAddress: stay.Bytes(), ValidatorAddress: valStay.Bytes(), Amount: staleStay},
			{DelegatorAddress: departing.Bytes(), ValidatorAddress: valDep1.Bytes(), Amount: dep1},
			{DelegatorAddress: departing.Bytes(), ValidatorAddress: valDep2.Bytes(), Amount: dep2},
		},
	}
	require.NoError(t, k.StakeSnapshots.Set(ctx, oldKey, oldSnap))
	require.NoError(t, k.ReporterPeriodData.Set(ctx, reporter, types.PeriodRewardData{
		Selectors: []*types.SelectorShare{
			{SelectorAddress: stay.Bytes(), Amount: staleStay},
			{SelectorAddress: departing.Bytes(), Amount: dep1.Add(dep2)},
		},
		Total:        oldTotal,
		RewardAmount: oldReward,
		Hash:         []byte("stale"),
	}))
	require.NoError(t, k.FlagStakeRecalc(ctx, reporter))
	require.NoError(t, k.RecalcAtTime.Set(ctx, reporter.Bytes(), now.Add(-time.Hour).Unix()))
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, uint64(ctx.BlockHeight())))

	del, val := bondedDelegation(stay, valStay, currentStay)
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("GetValidator", mock.Anything, valStay).Return(val, nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, stay, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		fn(del)
	})

	require.NoError(t, k.SnapshotReporterStakeNow(ctx, reporter))

	storedOld, err := k.StakeSnapshots.Get(ctx, oldKey)
	require.NoError(t, err)
	require.Equal(t, oldTotal, storedOld.Total)
	require.Len(t, storedOld.TokenOrigins, 3)

	latest, err := k.GetDelegationsAmount(ctx, reporter.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.False(t, latest.Total.IsNil())
	require.Equal(t, currentStay, latest.Total)
	require.Len(t, originsFor(latest, stay), 1)
	require.Equal(t, currentStay, originsFor(latest, stay)[0].Amount)
	require.Equal(t, valStay.Bytes(), originsFor(latest, stay)[0].ValidatorAddress)
	require.Empty(t, originsFor(latest, departing))
	require.Empty(t, originsFor(latest, locked))
	require.Equal(t, []uint64{1}, stakeSnapshotVersions(t, k, ctx, reporter.Bytes(), uint64(ctx.BlockHeight())))

	atOld, err := k.GetReporterTokensAtBlock(ctx, reporter.Bytes(), 5)
	require.NoError(t, err)
	require.Equal(t, oldTotal, atOld)
	atNew, err := k.GetReporterTokensAtBlock(ctx, reporter.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.Equal(t, currentStay, atNew)

	flagged, err := k.StakeRecalcFlag.Has(ctx, reporter.Bytes())
	require.NoError(t, err)
	require.False(t, flagged)
	recalcAt, err := k.RecalcAtTime.Get(ctx, reporter.Bytes())
	require.NoError(t, err)
	require.Equal(t, futureLock.Unix(), recalcAt)

	period, err := k.ReporterPeriodData.Get(ctx, reporter)
	require.NoError(t, err)
	require.Equal(t, currentStay, period.Total)
	require.True(t, period.RewardAmount.IsZero())
	require.Len(t, period.Selectors, 1)
	require.Equal(t, stay.Bytes(), period.Selectors[0].SelectorAddress)
	require.Equal(t, currentStay, period.Selectors[0].Amount)

	queued, err := k.DistributionQueue.Get(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, oldTotal, queued.Total)
	require.True(t, queued.RewardAmount.Equal(oldReward))
	require.Len(t, queued.Selectors, 2)

	// A matching walk still appends. The report path would reuse the previous row.
	require.NoError(t, k.SnapshotReporterStakeNow(ctx, reporter))
	require.Equal(t, []uint64{1, 2}, stakeSnapshotVersions(t, k, ctx, reporter.Bytes(), uint64(ctx.BlockHeight())))
	_, err = k.DistributionQueue.Get(ctx, 1)
	require.ErrorIs(t, err, collections.ErrNotFound)
	flagged, err = k.StakeRecalcFlag.Has(ctx, reporter.Bytes())
	require.NoError(t, err)
	require.False(t, flagged)
}

func TestSnapshotReporterStakeNowZeroTotal(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(8)

	reporter := sample.AccAddressBytes()
	departing := sample.AccAddressBytes()
	destination := sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, reporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
	require.NoError(t, k.Selectors.Set(ctx, departing, types.NewSelection(reporter, 1)))
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, collections.Join(reporter.Bytes(), departing.Bytes()), types.PendingSwitchEntry{
		ToReporter:  destination.Bytes(),
		UnlockBlock: 100,
	}))
	require.NoError(t, k.FlagStakeRecalc(ctx, reporter))

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)

	require.NoError(t, k.SnapshotReporterStakeNow(ctx, reporter))

	snap, err := k.GetDelegationsAmount(ctx, reporter.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.False(t, snap.Total.IsNil())
	require.True(t, snap.Total.IsZero())
	require.Empty(t, snap.TokenOrigins)

	tokens, err := k.GetReporterTokensAtBlock(ctx, reporter.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.True(t, tokens.IsZero())

	flagged, err := k.StakeRecalcFlag.Has(ctx, reporter.Bytes())
	require.NoError(t, err)
	require.False(t, flagged)
	period, err := k.ReporterPeriodData.Get(ctx, reporter)
	require.NoError(t, err)
	require.True(t, period.Total.IsZero())
	require.Empty(t, period.Selectors)
}

func TestSnapshotReporterStakeNowLeavesPendingSwitches(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(100)

	reporter := sample.AccAddressBytes()
	target := sample.AccAddressBytes()
	source := sample.AccAddressBytes()
	incoming := sample.AccAddressBytes()
	rep := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")
	require.NoError(t, k.Reporters.Set(ctx, reporter, rep))
	require.NoError(t, k.Reporters.Set(ctx, target, rep))
	require.NoError(t, k.Reporters.Set(ctx, source, rep))
	require.NoError(t, k.Selectors.Set(ctx, reporter, types.NewSelection(reporter, 1)))
	require.NoError(t, k.Selectors.Set(ctx, incoming, types.NewSelection(source, 1)))

	selfKey := collections.Join(reporter.Bytes(), reporter.Bytes())
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, selfKey, types.PendingSwitchEntry{
		ToReporter:  target.Bytes(),
		UnlockBlock: 1,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(target.Bytes(), reporter.Bytes()), reporter.Bytes()))
	inKey := collections.Join(source.Bytes(), incoming.Bytes())
	require.NoError(t, k.OutgoingPendingSwitches.Set(ctx, inKey, types.PendingSwitchEntry{
		ToReporter:  reporter.Bytes(),
		UnlockBlock: 1,
	}))
	require.NoError(t, k.IncomingPendingSwitchIdx.Set(ctx, collections.Join(reporter.Bytes(), incoming.Bytes()), source.Bytes()))
	require.NoError(t, k.ReporterPendingSwitchHeads.Set(ctx, reporter.Bytes(), types.ReporterPendingSwitchHead{
		OutgoingCount:     1,
		OutgoingMinUnlock: 1,
		IncomingCount:     1,
		IncomingMinUnlock: 1,
	}))

	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)

	require.NoError(t, k.SnapshotReporterStakeNow(ctx, reporter))

	hasSelf, err := k.OutgoingPendingSwitches.Has(ctx, selfKey)
	require.NoError(t, err)
	require.True(t, hasSelf)
	hasIncoming, err := k.OutgoingPendingSwitches.Has(ctx, inKey)
	require.NoError(t, err)
	require.True(t, hasIncoming)
	hasReporter, err := k.Reporters.Has(ctx, reporter.Bytes())
	require.NoError(t, err)
	require.True(t, hasReporter)
	sel, err := k.Selectors.Get(ctx, incoming.Bytes())
	require.NoError(t, err)
	require.Equal(t, source.Bytes(), sel.Reporter)

	_, _, _, _, err = k.GetReporterStake(ctx, reporter)
	require.ErrorIs(t, err, types.ErrReporterSelfDemoting)
	_, err = k.ReporterStake(ctx, reporter, []byte("qid"))
	require.ErrorIs(t, err, types.ErrReporterSelfDemoting)
	hasSelf, err = k.OutgoingPendingSwitches.Has(ctx, selfKey)
	require.NoError(t, err)
	require.True(t, hasSelf)
}

func TestSnapshotReporterStakeNowJailed(t *testing.T) {
	k, sk, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockHeight(4)

	reporter := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	valAddr := sdk.ValAddress(sample.AccAddressBytes())
	amount := math.NewInt(80)
	jailed := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "jailed")
	jailed.Jailed = true
	require.NoError(t, k.Reporters.Set(ctx, reporter, jailed))
	require.NoError(t, k.Selectors.Set(ctx, selector, types.NewSelection(reporter, 1)))
	require.NoError(t, k.FlagStakeRecalc(ctx, reporter))

	del, val := bondedDelegation(selector, valAddr, amount)
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet)
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil)
	sk.On("GetValidator", mock.Anything, valAddr).Return(val, nil)
	sk.On("IterateDelegatorDelegations", mock.Anything, selector, mock.AnythingOfType("func(types.Delegation) bool")).Return(nil).Run(func(args mock.Arguments) {
		fn := args.Get(2).(func(stakingtypes.Delegation) bool)
		fn(del)
	})

	require.NoError(t, k.SnapshotReporterStakeNow(ctx, reporter))
	snap, err := k.GetDelegationsAmount(ctx, reporter.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.Equal(t, amount, snap.Total)
	flagged, err := k.StakeRecalcFlag.Has(ctx, reporter.Bytes())
	require.NoError(t, err)
	require.False(t, flagged)

	require.NoError(t, k.FlagStakeRecalc(ctx, reporter))
	_, _, _, _, err = k.GetReporterStake(ctx, reporter)
	require.ErrorIs(t, err, types.ErrReporterJailed)
	_, _, _, _, err = k.GetReporterStakeView(ctx, reporter)
	require.ErrorIs(t, err, types.ErrReporterJailed)
	_, err = k.ReporterStake(ctx, reporter, []byte("qid"))
	require.ErrorIs(t, err, types.ErrReporterJailed)
}

func TestSnapshotReporterStakeNowCleanupBounded(t *testing.T) {
	k, _, _, _, _, ctx, _ := setupKeeper(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(500)
	reporter := sample.AccAddressBytes()
	require.NoError(t, k.Reporters.Set(ctx, reporter, types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))

	oldCount := keeper.MaxStakeSnapshotCleanup + 5
	for i := 1; i <= oldCount; i++ {
		require.NoError(t, k.StakeSnapshots.Set(ctx, collections.Join3(reporter.Bytes(), uint64(i), uint64(i)), types.DelegationsAmounts{Total: math.OneInt()}))
	}
	oracleKeeper := mocks.NewOracleKeeper(t)
	oracleKeeper.On("GetBlockHeightFromTimestamp", mock.Anything, ctx.BlockTime().Add(-keeper.StakeSnapshotRetention)).Return(uint64(250), nil)
	k.SetOracleKeeper(oracleKeeper)

	require.NoError(t, k.SnapshotReporterStakeNow(ctx, reporter))

	require.Equal(t, oldCount-keeper.MaxStakeSnapshotCleanup+1, countStakeSnapshots(t, k, ctx))
	_, err := k.StakeSnapshots.Get(ctx, collections.Join3(reporter.Bytes(), uint64(1), uint64(1)))
	require.Error(t, err)
	_, err = k.StakeSnapshots.Get(ctx, collections.Join3(reporter.Bytes(), uint64(oldCount), uint64(oldCount)))
	require.NoError(t, err)
	latest, err := k.GetDelegationsAmount(ctx, reporter.Bytes(), uint64(ctx.BlockHeight()))
	require.NoError(t, err)
	require.True(t, latest.Total.IsZero())
}

func stakeSnapshotVersions(t *testing.T, k keeper.Keeper, ctx sdk.Context, reporter []byte, block uint64) []uint64 {
	t.Helper()
	var versions []uint64
	err := k.StakeSnapshots.Walk(ctx, nil, func(key collections.Triple[[]byte, uint64, uint64], _ types.DelegationsAmounts) (bool, error) {
		if bytes.Equal(key.K1(), reporter) && key.K2() == block {
			versions = append(versions, key.K3())
		}
		return false, nil
	})
	require.NoError(t, err)
	return versions
}
