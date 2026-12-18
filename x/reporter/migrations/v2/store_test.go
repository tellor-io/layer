package v2_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	keepertest "github.com/tellor-io/layer/testutil/keeper"
	"github.com/tellor-io/layer/testutil/sample"
	"github.com/tellor-io/layer/x/reporter/keeper"
	v2 "github.com/tellor-io/layer/x/reporter/migrations/v2"
	"github.com/tellor-io/layer/x/reporter/mocks"
	reportermodule "github.com/tellor-io/layer/x/reporter/module"
	"github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/core/store"
	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkmodule "github.com/cosmos/cosmos-sdk/types/module"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

const upgradeHeight int64 = 1000

func TestMigrateStore_DuplicateOriginsPendingAndDeleted(t *testing.T) {
	k, _, _, _, _, ctx, storeService := keepertest.ReporterKeeper(t)
	r1, r2, r3 := sample.AccAddressBytes(), sample.AccAddressBytes(), sample.AccAddressBytes()
	gone := sample.AccAddressBytes()
	self1, self2, self3 := r1, r2, r3
	stay := sample.AccAddressBytes()
	copied := sample.AccAddressBytes()
	pendingSel := sample.AccAddressBytes()
	deleted := sample.AccAddressBytes()
	valA, valB := sample.AccAddressBytes(), sample.AccAddressBytes()

	for _, rep := range []sdk.AccAddress{r1, r2, r3, gone} {
		setReporter(t, k, ctx, rep)
	}
	selectReporter(t, k, ctx, self1, r1)
	selectReporter(t, k, ctx, self2, r2)
	selectReporter(t, k, ctx, self3, r3)
	selectReporter(t, k, ctx, stay, r1)
	selectReporter(t, k, ctx, copied, r3)
	selectReporter(t, k, ctx, pendingSel, r1)
	setPending(t, k, ctx, r1, pendingSel, r2)
	// History says the copy belongs on r1. Ownership is the live selection, which is r3.
	require.NoError(t, k.SelectorReporterSwitches.Set(ctx, copied.Bytes(), types.SelectorReporterSwitches{
		Switches: []types.SelectorReporterSwitch{{
			OriginalReporter: r3.Bytes(),
			BeganHeight:      1,
			CompletedHeight:  2,
		}},
	}))

	historical := amounts(999, origin(stay, valA, 999))
	setSnap(t, k, ctx, r1, 20, 1, historical)
	r1Newest := amounts(143,
		origin(self1, valA, 1),
		origin(stay, valA, 10),
		origin(copied, valA, 60),
		origin(copied, valB, 40),
		origin(pendingSel, valA, 25),
		origin(deleted, valA, 7),
	)
	setSnap(t, k, ctx, r1, 40, 2, r1Newest)
	// A later report must not replace the versioned snapshot as the source.
	laterReport := amounts(5000, origin(copied, valA, 5000))
	require.NoError(t, k.ReportByBlock.Set(ctx, collections.Join3(r1.Bytes(), uint64(90), []byte("q")), laterReport))

	r2Newest := amounts(126,
		origin(self2, valA, 1),
		origin(copied, valA, 100),
		origin(pendingSel, valA, 25),
	)
	setSnap(t, k, ctx, r2, 30, 1, r2Newest)
	r3Newest := amounts(26,
		origin(self3, valA, 1),
		origin(pendingSel, valA, 25),
	)
	setSnap(t, k, ctx, r3, 35, 1, r3Newest)
	goneNewest := amounts(9, origin(deleted, valA, 9))
	setSnap(t, k, ctx, gone, 12, 1, goneNewest)

	before := countSnapshots(t, k, ctx)
	ctx = migrateAt(t, ctx, storeService, upgradeHeight)

	require.Equal(t, before+4, countSnapshots(t, k, ctx))
	requireSnapEqual(t, historical, mustGetSnap(t, k, ctx, r1, 20, 1))
	requireSnapEqual(t, r1Newest, mustGetSnap(t, k, ctx, r1, 40, 2))
	requireSnapEqual(t, r2Newest, mustGetSnap(t, k, ctx, r2, 30, 1))
	requireSnapEqual(t, r3Newest, mustGetSnap(t, k, ctx, r3, 35, 1))
	requireSnapEqual(t, goneNewest, mustGetSnap(t, k, ctx, gone, 12, 1))
	gotReport, err := k.ReportByBlock.Get(ctx, collections.Join3(r1.Bytes(), uint64(90), []byte("q")))
	require.NoError(t, err)
	requireSnapEqual(t, laterReport, gotReport)

	block, _, got := newestSnap(t, k, ctx, r1)
	require.Equal(t, uint64(upgradeHeight), block)
	requireOrigins(t, got, 11, origin(self1, valA, 1), origin(stay, valA, 10))

	block, _, got = newestSnap(t, k, ctx, r2)
	require.Equal(t, uint64(upgradeHeight), block)
	requireOrigins(t, got, 1, origin(self2, valA, 1))

	block, _, got = newestSnap(t, k, ctx, r3)
	require.Equal(t, uint64(upgradeHeight), block)
	requireOrigins(t, got, 1, origin(self3, valA, 1))
	for _, origin := range got.TokenOrigins {
		require.False(t, bytes.Equal(origin.DelegatorAddress, copied.Bytes()))
	}

	block, _, got = newestSnap(t, k, ctx, gone)
	require.Equal(t, uint64(upgradeHeight), block)
	require.True(t, got.Total.IsZero())
	require.Empty(t, got.TokenOrigins)

	history, err := k.SelectorReporterSwitches.Get(ctx, copied.Bytes())
	require.NoError(t, err)
	require.Equal(t, uint64(2), history.Switches[0].CompletedHeight)
}

func TestMigrateStore_VersionedReportByBlockAndLegacySources(t *testing.T) {
	k, _, _, _, _, ctx, storeService := keepertest.ReporterKeeper(t)
	versioned := sample.AccAddressBytes()
	byBlock := sample.AccAddressBytes()
	legacy := sample.AccAddressBytes()
	sameHeight := sample.AccAddressBytes()
	foreign := sample.AccAddressBytes()
	val := sample.AccAddressBytes()

	for _, rep := range []sdk.AccAddress{versioned, byBlock, legacy, sameHeight} {
		setReporter(t, k, ctx, rep)
		selectReporter(t, k, ctx, rep, rep)
	}
	// foreign has no selector row, so every source drops it.

	versionedSnap := amounts(4, origin(versioned, val, 4))
	setSnap(t, k, ctx, versioned, 10, 1, versionedSnap)
	ignoredReport := amounts(80, origin(versioned, val, 4), origin(foreign, val, 76))
	require.NoError(t, k.ReportByBlock.Set(ctx, collections.Join3(versioned.Bytes(), uint64(50), []byte("later")), ignoredReport))

	olderByBlock := amounts(77, origin(byBlock, val, 77))
	require.NoError(t, k.ReportByBlock.Set(ctx, collections.Join3(byBlock.Bytes(), uint64(4), []byte("old")), olderByBlock))
	sameBlockLower := amounts(3, origin(byBlock, val, 3))
	require.NoError(t, k.ReportByBlock.Set(ctx, collections.Join3(byBlock.Bytes(), uint64(8), []byte("a")), sameBlockLower))
	sameBlockHigher := amounts(11, origin(byBlock, val, 3), origin(foreign, val, 8))
	require.NoError(t, k.ReportByBlock.Set(ctx, collections.Join3(byBlock.Bytes(), uint64(8), []byte("b")), sameBlockHigher))

	olderLegacy := amounts(15, origin(legacy, val, 15))
	require.NoError(t, k.Report.Set(ctx, collections.Join([]byte("old"), collections.Join(legacy.Bytes(), uint64(2))), olderLegacy))
	legacyNewest := amounts(9, origin(legacy, val, 2), origin(foreign, val, 7))
	require.NoError(t, k.Report.Set(ctx, collections.Join([]byte("new"), collections.Join(legacy.Bytes(), uint64(6))), legacyNewest))

	poisonedAtUpgrade := amounts(30, origin(sameHeight, val, 5), origin(foreign, val, 25))
	setSnap(t, k, ctx, sameHeight, uint64(upgradeHeight), 7, poisonedAtUpgrade)

	ctx = migrateAt(t, ctx, storeService, upgradeHeight)

	require.Equal(t, 1, snapshotCount(t, k, ctx, versioned))
	requireSnapEqual(t, versionedSnap, mustGetSnap(t, k, ctx, versioned, 10, 1))
	got, err := k.ReportByBlock.Get(ctx, collections.Join3(versioned.Bytes(), uint64(50), []byte("later")))
	require.NoError(t, err)
	requireSnapEqual(t, ignoredReport, got)

	block, _, got := newestSnap(t, k, ctx, byBlock)
	require.Equal(t, uint64(upgradeHeight), block)
	requireOrigins(t, got, 3, origin(byBlock, val, 3))
	got, err = k.ReportByBlock.Get(ctx, collections.Join3(byBlock.Bytes(), uint64(4), []byte("old")))
	require.NoError(t, err)
	requireSnapEqual(t, olderByBlock, got)
	got, err = k.ReportByBlock.Get(ctx, collections.Join3(byBlock.Bytes(), uint64(8), []byte("a")))
	require.NoError(t, err)
	requireSnapEqual(t, sameBlockLower, got)
	got, err = k.ReportByBlock.Get(ctx, collections.Join3(byBlock.Bytes(), uint64(8), []byte("b")))
	require.NoError(t, err)
	requireSnapEqual(t, sameBlockHigher, got)
	_, err = k.StakeSnapshots.Get(ctx, collections.Join3(byBlock.Bytes(), uint64(8), uint64(1)))
	require.ErrorIs(t, err, collections.ErrNotFound)

	block, _, got = newestSnap(t, k, ctx, legacy)
	require.Equal(t, uint64(upgradeHeight), block)
	requireOrigins(t, got, 2, origin(legacy, val, 2))
	got, err = k.Report.Get(ctx, collections.Join([]byte("old"), collections.Join(legacy.Bytes(), uint64(2))))
	require.NoError(t, err)
	requireSnapEqual(t, olderLegacy, got)
	got, err = k.Report.Get(ctx, collections.Join([]byte("new"), collections.Join(legacy.Bytes(), uint64(6))))
	require.NoError(t, err)
	requireSnapEqual(t, legacyNewest, got)

	requireSnapEqual(t, poisonedAtUpgrade, mustGetSnap(t, k, ctx, sameHeight, uint64(upgradeHeight), 7))
	block, version, got := newestSnap(t, k, ctx, sameHeight)
	require.Equal(t, uint64(upgradeHeight), block)
	require.Equal(t, uint64(8), version)
	requireOrigins(t, got, 5, origin(sameHeight, val, 5))
}

func TestMigrateStore_RewardsSecondRunAndUnchangedPeriod(t *testing.T) {
	k, _, _, _, _, ctx, storeService := keepertest.ReporterKeeper(t)
	existing := sample.AccAddressBytes()
	removed := sample.AccAddressBytes()
	unchanged := sample.AccAddressBytes()
	created := sample.AccAddressBytes()
	elsewhere := sample.AccAddressBytes()
	deleted := sample.AccAddressBytes()
	val := sample.AccAddressBytes()

	for _, rep := range []sdk.AccAddress{existing, unchanged, created, elsewhere} {
		setReporter(t, k, ctx, rep)
	}
	selectReporter(t, k, ctx, existing, existing)
	selectReporter(t, k, ctx, unchanged, unchanged)
	selectReporter(t, k, ctx, created, created)
	selectReporter(t, k, ctx, elsewhere, elsewhere)

	setSnap(t, k, ctx, existing, 10, 1, amounts(55, origin(existing, val, 5), origin(elsewhere, val, 50)))
	existingPeriod := types.PeriodRewardData{
		Selectors: []*types.SelectorShare{
			{SelectorAddress: elsewhere.Bytes(), Amount: math.NewInt(50)},
			{SelectorAddress: existing.Bytes(), Amount: math.NewInt(5)},
		},
		Total:        math.NewInt(55),
		RewardAmount: math.LegacyNewDec(7),
		Hash:         []byte("old"),
	}
	require.NoError(t, k.ReporterPeriodData.Set(ctx, existing.Bytes(), existingPeriod))

	setSnap(t, k, ctx, removed, 11, 1, amounts(4, origin(deleted, val, 4)))
	removedPeriod := types.PeriodRewardData{
		Selectors:    []*types.SelectorShare{{SelectorAddress: deleted.Bytes(), Amount: math.NewInt(4)}},
		Total:        math.NewInt(4),
		RewardAmount: math.LegacyNewDec(3),
		Hash:         []byte("removed"),
	}
	require.NoError(t, k.ReporterPeriodData.Set(ctx, removed.Bytes(), removedPeriod))

	setSnap(t, k, ctx, unchanged, 12, 1, amounts(6, origin(unchanged, val, 6)))
	unchangedPeriod := types.PeriodRewardData{
		Selectors:    []*types.SelectorShare{{SelectorAddress: unchanged.Bytes(), Amount: math.NewInt(6)}},
		Total:        math.NewInt(6),
		RewardAmount: math.LegacyNewDec(9),
		Hash:         []byte("stay"),
	}
	require.NoError(t, k.ReporterPeriodData.Set(ctx, unchanged.Bytes(), unchangedPeriod))

	setSnap(t, k, ctx, created, 13, 1, amounts(3, origin(created, val, 1), origin(deleted, val, 2)))

	before := countSnapshots(t, k, ctx)
	ctx = migrateAt(t, ctx, storeService, upgradeHeight)

	existingQueued, ok := queuedFor(t, k, ctx, existing)
	require.True(t, ok)
	require.True(t, existingQueued.RewardAmount.Equal(math.LegacyNewDec(7)))
	require.True(t, existingQueued.Total.Equal(math.NewInt(55)))
	require.Len(t, existingQueued.Selectors, 2)
	require.Equal(t, elsewhere.Bytes(), existingQueued.Selectors[0].SelectorAddress)
	require.True(t, existingQueued.Selectors[0].Amount.Equal(math.NewInt(50)))
	require.Equal(t, existing.Bytes(), existingQueued.Selectors[1].SelectorAddress)

	existingNow, err := k.ReporterPeriodData.Get(ctx, existing.Bytes())
	require.NoError(t, err)
	require.True(t, existingNow.RewardAmount.IsZero())
	require.True(t, existingNow.Total.Equal(math.NewInt(5)))
	require.Len(t, existingNow.Selectors, 1)
	require.Equal(t, existing.Bytes(), existingNow.Selectors[0].SelectorAddress)
	require.True(t, existingNow.Selectors[0].Amount.Equal(math.NewInt(5)))
	require.Equal(t, hashShares(existingNow.Selectors, existingNow.Total), existingNow.Hash)

	removedQueued, ok := queuedFor(t, k, ctx, removed)
	require.True(t, ok)
	require.True(t, removedQueued.RewardAmount.Equal(math.LegacyNewDec(3)))
	require.Equal(t, deleted.Bytes(), removedQueued.Selectors[0].SelectorAddress)
	removedNow, err := k.ReporterPeriodData.Get(ctx, removed.Bytes())
	require.NoError(t, err)
	require.Equal(t, []byte("removed"), removedNow.Hash)
	require.True(t, removedNow.RewardAmount.Equal(removedPeriod.RewardAmount))
	require.True(t, removedNow.Total.Equal(math.NewInt(4)))
	_, err = k.Reporters.Get(ctx, removed.Bytes())
	require.ErrorIs(t, err, collections.ErrNotFound)

	unchangedNow, err := k.ReporterPeriodData.Get(ctx, unchanged.Bytes())
	require.NoError(t, err)
	require.Equal(t, []byte("stay"), unchangedNow.Hash)
	require.True(t, unchangedNow.RewardAmount.Equal(math.LegacyNewDec(9)))
	_, ok = queuedFor(t, k, ctx, unchanged)
	require.False(t, ok)

	createdNow, err := k.ReporterPeriodData.Get(ctx, created.Bytes())
	require.NoError(t, err)
	require.True(t, createdNow.RewardAmount.IsZero())
	require.True(t, createdNow.Total.Equal(math.NewInt(1)))
	require.Len(t, createdNow.Selectors, 1)
	_, ok = queuedFor(t, k, ctx, created)
	require.False(t, ok)

	counter, err := k.DistributionQueueCounter.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(2), counter.Tail)
	require.Equal(t, before+3, countSnapshots(t, k, ctx))

	ctx = migrateAt(t, ctx, storeService, upgradeHeight)
	require.Equal(t, before+3, countSnapshots(t, k, ctx))
	counter, err = k.DistributionQueueCounter.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(2), counter.Tail)
	unchangedNow, err = k.ReporterPeriodData.Get(ctx, unchanged.Bytes())
	require.NoError(t, err)
	require.True(t, unchangedNow.RewardAmount.Equal(math.LegacyNewDec(9)))

	ctx = migrateAt(t, ctx, storeService, upgradeHeight+100)
	require.Equal(t, before+3, countSnapshots(t, k, ctx))
	counter, err = k.DistributionQueueCounter.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(2), counter.Tail)
}

func TestMigrateStore_NoLiveDelegationWalk(t *testing.T) {
	t.Run("jailed", func(t *testing.T) {
		k, sk, _, _, _, ctx, storeService := keepertest.ReporterKeeper(t)
		jailed := sample.AccAddressBytes()
		moved := sample.AccAddressBytes()
		home := sample.AccAddressBytes()
		val := sample.AccAddressBytes()
		row := types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "jailed")
		row.Jailed = true
		require.NoError(t, k.Reporters.Set(ctx, jailed.Bytes(), row))
		setReporter(t, k, ctx, home)
		selectReporter(t, k, ctx, jailed, jailed)
		selectReporter(t, k, ctx, moved, home)
		setSnap(t, k, ctx, jailed, 5, 1, amounts(48, origin(jailed, val, 8), origin(moved, val, 40)))

		ctx = migrateAt(t, ctx, storeService, upgradeHeight)

		_, _, got := newestSnap(t, k, ctx, jailed)
		requireOrigins(t, got, 8, origin(jailed, val, 8))
		stored, err := k.Reporters.Get(ctx, jailed.Bytes())
		require.NoError(t, err)
		require.True(t, stored.Jailed)
		assertNoStakeWalk(t, sk)
	})

	t.Run("self-demoting", func(t *testing.T) {
		k, sk, _, _, _, ctx, storeService := keepertest.ReporterKeeper(t)
		demoting := sample.AccAddressBytes()
		customer := sample.AccAddressBytes()
		moved := sample.AccAddressBytes()
		dest := sample.AccAddressBytes()
		home := sample.AccAddressBytes()
		val := sample.AccAddressBytes()
		setReporter(t, k, ctx, demoting)
		setReporter(t, k, ctx, dest)
		setReporter(t, k, ctx, home)
		selectReporter(t, k, ctx, demoting, demoting)
		selectReporter(t, k, ctx, customer, demoting)
		selectReporter(t, k, ctx, moved, home)
		setPending(t, k, ctx, demoting, demoting, dest)
		setSnap(t, k, ctx, demoting, 5, 1, amounts(59,
			origin(customer, val, 15),
			origin(demoting, val, 4),
			origin(moved, val, 40),
		))

		ctx = migrateAt(t, ctx, storeService, upgradeHeight)

		_, _, got := newestSnap(t, k, ctx, demoting)
		requireOrigins(t, got, 15, origin(customer, val, 15))
		has, err := k.OutgoingPendingSwitches.Has(ctx, collections.Join(demoting.Bytes(), demoting.Bytes()))
		require.NoError(t, err)
		require.True(t, has)
		assertNoStakeWalk(t, sk)
	})
}

func TestMigrateStore_FlagsCorrectedReporters(t *testing.T) {
	k, _, _, _, _, ctx, storeService := keepertest.ReporterKeeper(t)
	corrected := sample.AccAddressBytes()
	unchanged := sample.AccAddressBytes()
	removed := sample.AccAddressBytes()
	stay := sample.AccAddressBytes()
	copied := sample.AccAddressBytes()
	home := sample.AccAddressBytes()
	deleted := sample.AccAddressBytes()
	val := sample.AccAddressBytes()

	setReporter(t, k, ctx, corrected)
	setReporter(t, k, ctx, unchanged)
	setReporter(t, k, ctx, home)
	selectReporter(t, k, ctx, corrected, corrected)
	selectReporter(t, k, ctx, unchanged, unchanged)
	selectReporter(t, k, ctx, stay, corrected)
	selectReporter(t, k, ctx, copied, home)
	selectReporter(t, k, ctx, home, home)

	setSnap(t, k, ctx, corrected, 5, 1, amounts(70, origin(corrected, val, 10), origin(stay, val, 20), origin(copied, val, 40)))
	setSnap(t, k, ctx, unchanged, 6, 1, amounts(8, origin(unchanged, val, 8)))
	setSnap(t, k, ctx, removed, 7, 1, amounts(9, origin(deleted, val, 9)))
	require.NoError(t, k.FlagStakeRecalc(ctx, unchanged))

	ctx = migrateAt(t, ctx, storeService, upgradeHeight)

	flagged, err := k.StakeRecalcFlag.Has(ctx, corrected.Bytes())
	require.NoError(t, err)
	require.True(t, flagged)
	flagged, err = k.StakeRecalcFlag.Has(ctx, removed.Bytes())
	require.NoError(t, err)
	require.True(t, flagged)
	_, err = k.Reporters.Get(ctx, removed.Bytes())
	require.ErrorIs(t, err, collections.ErrNotFound)
	flagged, err = k.StakeRecalcFlag.Has(ctx, unchanged.Bytes())
	require.NoError(t, err)
	require.True(t, flagged, "migration must not clear an existing flag")

	block, _, got := newestSnap(t, k, ctx, corrected)
	require.Equal(t, uint64(upgradeHeight), block)
	requireOrigins(t, got, 30, origin(corrected, val, 10), origin(stay, val, 20))
	require.Equal(t, 1, snapshotCount(t, k, ctx, unchanged))
	block, _, got = newestSnap(t, k, ctx, removed)
	require.Equal(t, uint64(upgradeHeight), block)
	require.True(t, got.Total.IsZero())

	before := countSnapshots(t, k, ctx)
	ctx = migrateAt(t, ctx, storeService, upgradeHeight)
	require.Equal(t, before, countSnapshots(t, k, ctx))
	flagged, err = k.StakeRecalcFlag.Has(ctx, corrected.Bytes())
	require.NoError(t, err)
	require.True(t, flagged)
	flagged, err = k.StakeRecalcFlag.Has(ctx, unchanged.Bytes())
	require.NoError(t, err)
	require.True(t, flagged)
}

func TestMigrateStore_UnchangedReporterIsNotFlagged(t *testing.T) {
	k, _, _, _, _, ctx, storeService := keepertest.ReporterKeeper(t)
	unchanged := sample.AccAddressBytes()
	val := sample.AccAddressBytes()
	setReporter(t, k, ctx, unchanged)
	selectReporter(t, k, ctx, unchanged, unchanged)
	setSnap(t, k, ctx, unchanged, 6, 1, amounts(8, origin(unchanged, val, 8)))

	flagged, err := k.StakeRecalcFlag.Has(ctx, unchanged.Bytes())
	require.NoError(t, err)
	require.False(t, flagged)

	ctx = migrateAt(t, ctx, storeService, upgradeHeight)

	flagged, err = k.StakeRecalcFlag.Has(ctx, unchanged.Bytes())
	require.NoError(t, err)
	require.False(t, flagged)
	require.Equal(t, 1, snapshotCount(t, k, ctx, unchanged))
}

func TestMigrateStore_NextReportWalksLiveStakeAfterCorrection(t *testing.T) {
	k, sk, _, _, _, ctx, storeService := keepertest.ReporterKeeper(t)
	reporter := sample.AccAddressBytes()
	stay := sample.AccAddressBytes()
	copied := sample.AccAddressBytes()
	home := sample.AccAddressBytes()
	val := sample.AccAddressBytes()

	setReporter(t, k, ctx, reporter)
	setReporter(t, k, ctx, home)
	selectReporter(t, k, ctx, reporter, reporter)
	selectReporter(t, k, ctx, stay, reporter)
	selectReporter(t, k, ctx, copied, home)
	selectReporter(t, k, ctx, home, home)

	storedRemaining := int64(30)
	copiedAmt := int64(40)
	setSnap(t, k, ctx, reporter, 5, 1, amounts(storedRemaining+copiedAmt,
		origin(reporter, val, 10),
		origin(stay, val, 20),
		origin(copied, val, copiedAmt),
	))
	require.NoError(t, k.LastValSetUpdateHeight.Set(ctx, 7))

	ctx = migrateAt(t, ctx, storeService, 50)

	flagged, err := k.StakeRecalcFlag.Has(ctx, reporter.Bytes())
	require.NoError(t, err)
	require.True(t, flagged)
	block, _, corrected := newestSnap(t, k, ctx, reporter)
	require.Equal(t, uint64(50), block)
	requireOrigins(t, corrected, storedRemaining, origin(reporter, val, 10), origin(stay, val, 20))
	atUpgrade, err := k.GetReporterTokensAtBlock(ctx, reporter.Bytes(), 50)
	require.NoError(t, err)
	require.True(t, atUpgrade.Equal(math.NewInt(storedRemaining)))
	beforeUpgrade, err := k.GetReporterTokensAtBlock(ctx, reporter.Bytes(), 5)
	require.NoError(t, err)
	require.True(t, beforeUpgrade.Equal(math.NewInt(storedRemaining+copiedAmt)))

	liveReporter := math.NewInt(11)
	liveStay := math.NewInt(25)
	liveTotal := liveReporter.Add(liveStay)
	walks := mockBondedStake(sk, func(addr sdk.AccAddress) math.Int {
		switch {
		case bytes.Equal(addr, reporter.Bytes()):
			return liveReporter
		case bytes.Equal(addr, stay.Bytes()):
			return liveStay
		default:
			return math.ZeroInt()
		}
	})

	ctx = ctx.WithBlockHeight(51)
	got, err := k.ReporterStake(ctx, reporter, nil)
	require.NoError(t, err)
	require.Truef(t, got.Equal(liveTotal), "next report walked live stake %s, correction snapshot was %d", got, storedRemaining)
	require.False(t, got.Equal(math.NewInt(storedRemaining)))
	require.Greater(t, *walks, 0)
}

func TestMigrateStore_UnderflowFails(t *testing.T) {
	t.Run("total below removed origin", func(t *testing.T) {
		k, _, _, _, _, ctx, storeService := keepertest.ReporterKeeper(t)
		reporter := sample.AccAddressBytes()
		deleted := sample.AccAddressBytes()
		val := sample.AccAddressBytes()
		setReporter(t, k, ctx, reporter)
		stored := amounts(3, origin(deleted, val, 10))
		setSnap(t, k, ctx, reporter, 4, 1, stored)

		ctx = ctx.WithBlockHeight(upgradeHeight)
		err := v2.MigrateStore(ctx, storeService, codec.NewProtoCodec(codectypes.NewInterfaceRegistry()))
		require.ErrorIs(t, err, v2.ErrStakeCorrectionUnderflow)
		require.Equal(t, 1, countSnapshots(t, k, ctx))
		requireSnapEqual(t, stored, mustGetSnap(t, k, ctx, reporter, 4, 1))
	})

	t.Run("nil total", func(t *testing.T) {
		k, _, _, _, _, ctx, storeService := keepertest.ReporterKeeper(t)
		reporter := sample.AccAddressBytes()
		deleted := sample.AccAddressBytes()
		val := sample.AccAddressBytes()
		setReporter(t, k, ctx, reporter)
		stored := types.DelegationsAmounts{TokenOrigins: []*types.TokenOriginInfo{origin(deleted, val, 5)}}
		setSnap(t, k, ctx, reporter, 4, 1, stored)

		ctx = ctx.WithBlockHeight(upgradeHeight)
		err := v2.MigrateStore(ctx, storeService, codec.NewProtoCodec(codectypes.NewInterfaceRegistry()))
		require.ErrorIs(t, err, v2.ErrStakeCorrectionUnderflow)
		require.Equal(t, 1, countSnapshots(t, k, ctx))
	})
}

func TestConsensusVersionAndMigrationRegistration(t *testing.T) {
	require.Equal(t, uint64(2), reportermodule.AppModule{}.ConsensusVersion())

	k, _, bk, _, ak, ctx, _ := keepertest.ReporterKeeper(t)
	registry := codectypes.NewInterfaceRegistry()
	types.RegisterInterfaces(registry)
	cdc := codec.NewProtoCodec(registry)
	msgRouter := baseapp.NewMsgServiceRouter()
	msgRouter.SetInterfaceRegistry(registry)
	queryRouter := baseapp.NewGRPCQueryRouter()
	queryRouter.SetInterfaceRegistry(registry)
	cfg := sdkmodule.NewConfigurator(cdc, msgRouter, queryRouter)

	am := reportermodule.NewAppModule(cdc, k, ak, bk)
	mm := sdkmodule.NewManager(am)
	require.NoError(t, mm.RegisterServices(cfg))

	ctx = ctx.WithBlockHeight(77)
	vm, err := mm.RunMigrations(ctx, cfg, sdkmodule.VersionMap{types.ModuleName: 1})
	require.NoError(t, err)
	require.Equal(t, uint64(2), vm[types.ModuleName])
}

func BenchmarkMigrateStoreProductionSize(b *testing.B) {
	// One pass over every retained snapshot. 40 reporters with 1,000 rows each
	// stands in for a busy slice of the 60-day snapshot window.
	const reporters = 40
	const rows = 1000
	for n := 0; n < b.N; n++ {
		b.StopTimer()
		k, _, _, _, _, ctx, storeService := keepertest.ReporterKeeper(b)
		copied := sample.AccAddressBytes()
		home := sample.AccAddressBytes()
		val := sample.AccAddressBytes()
		setReporter(b, k, ctx, home)
		selectReporter(b, k, ctx, copied, home)
		for i := 0; i < reporters; i++ {
			rep := sdk.AccAddress([]byte{byte(i + 1), byte(i >> 8), 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20})
			setReporter(b, k, ctx, rep)
			selectReporter(b, k, ctx, rep, rep)
			for row := 0; row < rows-1; row++ {
				setSnap(b, k, ctx, rep, uint64(row+1), 1, amounts(1, origin(rep, val, 1)))
			}
			setSnap(b, k, ctx, rep, rows, 1, amounts(11, origin(rep, val, 1), origin(copied, val, 10)))
		}
		cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
		ctx = ctx.WithBlockHeight(upgradeHeight)
		b.StartTimer()
		if err := v2.MigrateStore(ctx, storeService, cdc); err != nil {
			b.Fatal(err)
		}
	}
}

func migrateAt(tb testing.TB, ctx sdk.Context, storeService store.KVStoreService, height int64) sdk.Context {
	tb.Helper()
	ctx = ctx.WithBlockHeight(height)
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	require.NoError(tb, v2.MigrateStore(ctx, storeService, cdc))
	return ctx
}

func setReporter(tb testing.TB, k keeper.Keeper, ctx sdk.Context, addr sdk.AccAddress) {
	tb.Helper()
	require.NoError(tb, k.Reporters.Set(ctx, addr.Bytes(), types.NewReporter(types.DefaultMinCommissionRate, types.DefaultMinLoya, "reporter")))
}

func selectReporter(tb testing.TB, k keeper.Keeper, ctx sdk.Context, selector, reporter sdk.AccAddress) {
	tb.Helper()
	require.NoError(tb, k.Selectors.Set(ctx, selector.Bytes(), types.NewSelection(reporter, 1)))
}

func setPending(tb testing.TB, k keeper.Keeper, ctx sdk.Context, from, selector, to sdk.AccAddress) {
	tb.Helper()
	require.NoError(tb, k.OutgoingPendingSwitches.Set(ctx, collections.Join(from.Bytes(), selector.Bytes()), types.PendingSwitchEntry{
		ToReporter:  to.Bytes(),
		UnlockBlock: 50,
	}))
}

func origin(del, val sdk.AccAddress, amt int64) *types.TokenOriginInfo {
	return &types.TokenOriginInfo{DelegatorAddress: del.Bytes(), ValidatorAddress: val.Bytes(), Amount: math.NewInt(amt)}
}

func amounts(total int64, origins ...*types.TokenOriginInfo) types.DelegationsAmounts {
	return types.DelegationsAmounts{Total: math.NewInt(total), TokenOrigins: origins}
}

func setSnap(tb testing.TB, k keeper.Keeper, ctx sdk.Context, reporter sdk.AccAddress, block, version uint64, snap types.DelegationsAmounts) {
	tb.Helper()
	require.NoError(tb, k.StakeSnapshots.Set(ctx, collections.Join3(reporter.Bytes(), block, version), snap))
}

func mustGetSnap(tb testing.TB, k keeper.Keeper, ctx sdk.Context, reporter sdk.AccAddress, block, version uint64) types.DelegationsAmounts {
	tb.Helper()
	got, err := k.StakeSnapshots.Get(ctx, collections.Join3(reporter.Bytes(), block, version))
	require.NoError(tb, err)
	return got
}

func newestSnap(tb testing.TB, k keeper.Keeper, ctx sdk.Context, reporter sdk.AccAddress) (uint64, uint64, types.DelegationsAmounts) {
	tb.Helper()
	rng := new(collections.Range[collections.Triple[[]byte, uint64, uint64]]).
		StartInclusive(collections.Join3(reporter.Bytes(), uint64(0), uint64(0))).
		EndInclusive(collections.Join3(reporter.Bytes(), ^uint64(0), ^uint64(0))).
		Descending()
	iter, err := k.StakeSnapshots.Iterate(ctx, rng)
	require.NoError(tb, err)
	defer iter.Close()
	require.True(tb, iter.Valid())
	kv, err := iter.KeyValue()
	require.NoError(tb, err)
	return kv.Key.K2(), kv.Key.K3(), kv.Value
}

func countSnapshots(tb testing.TB, k keeper.Keeper, ctx sdk.Context) int {
	tb.Helper()
	n := 0
	err := k.StakeSnapshots.Walk(ctx, nil, func(collections.Triple[[]byte, uint64, uint64], types.DelegationsAmounts) (bool, error) {
		n++
		return false, nil
	})
	require.NoError(tb, err)
	return n
}

func snapshotCount(tb testing.TB, k keeper.Keeper, ctx sdk.Context, reporter sdk.AccAddress) int {
	tb.Helper()
	n := 0
	err := k.StakeSnapshots.Walk(ctx, collections.NewPrefixedTripleRange[[]byte, uint64, uint64](reporter.Bytes()), func(collections.Triple[[]byte, uint64, uint64], types.DelegationsAmounts) (bool, error) {
		n++
		return false, nil
	})
	require.NoError(tb, err)
	return n
}

func requireOrigins(tb testing.TB, got types.DelegationsAmounts, total int64, origins ...*types.TokenOriginInfo) {
	tb.Helper()
	require.Truef(tb, got.Total.Equal(math.NewInt(total)), "total %s", got.Total)
	require.Len(tb, got.TokenOrigins, len(origins))
	for i, want := range origins {
		require.Equal(tb, want.DelegatorAddress, got.TokenOrigins[i].DelegatorAddress)
		require.Equal(tb, want.ValidatorAddress, got.TokenOrigins[i].ValidatorAddress)
		require.True(tb, want.Amount.Equal(got.TokenOrigins[i].Amount))
	}
}

func requireSnapEqual(tb testing.TB, want, got types.DelegationsAmounts) {
	tb.Helper()
	if want.Total.IsNil() {
		require.True(tb, got.Total.IsNil())
	} else {
		require.Truef(tb, want.Total.Equal(got.Total), "total %s", got.Total)
	}
	require.Len(tb, got.TokenOrigins, len(want.TokenOrigins))
	for i, origin := range want.TokenOrigins {
		require.Equal(tb, origin.DelegatorAddress, got.TokenOrigins[i].DelegatorAddress)
		require.Equal(tb, origin.ValidatorAddress, got.TokenOrigins[i].ValidatorAddress)
		require.True(tb, origin.Amount.Equal(got.TokenOrigins[i].Amount))
	}
}

func queuedFor(tb testing.TB, k keeper.Keeper, ctx sdk.Context, reporter sdk.AccAddress) (types.DistributionQueueItem, bool) {
	tb.Helper()
	var found types.DistributionQueueItem
	ok := false
	err := k.DistributionQueue.Walk(ctx, nil, func(_ uint64, item types.DistributionQueueItem) (bool, error) {
		if bytes.Equal(item.Reporter, reporter.Bytes()) {
			found = item
			ok = true
			return true, nil
		}
		return false, nil
	})
	require.NoError(tb, err)
	return found, ok
}

func hashShares(shares []*types.SelectorShare, total math.Int) []byte {
	hasher := sha256.New()
	for _, share := range shares {
		hasher.Write(share.SelectorAddress)
		hasher.Write(share.Amount.BigInt().Bytes())
	}
	hasher.Write(total.BigInt().Bytes())
	return hasher.Sum(nil)
}

func assertNoStakeWalk(t *testing.T, sk *mocks.StakingKeeper) {
	t.Helper()
	sk.AssertNotCalled(t, "GetValidatorSet")
	sk.AssertNotCalled(t, "IterateDelegatorDelegations", mock.Anything, mock.Anything, mock.Anything)
	sk.AssertNotCalled(t, "GetDelegation", mock.Anything, mock.Anything, mock.Anything)
	sk.AssertNotCalled(t, "GetValidator", mock.Anything, mock.Anything)
}

// mockBondedStake serves one bonded delegation per selector. The returned counter
// increments on every delegation walk.
func mockBondedStake(sk *mocks.StakingKeeper, amountOf func(sdk.AccAddress) math.Int) *int {
	validatorSet := new(mocks.ValidatorSet)
	sk.On("GetValidatorSet").Return(validatorSet).Maybe()
	validatorSet.On("MaxValidators", mock.Anything).Return(uint32(100), nil).Maybe()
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
