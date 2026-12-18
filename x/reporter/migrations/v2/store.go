package v2

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"

	"github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/core/store"
	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// ErrStakeCorrectionUnderflow is returned when removing a stored origin would
// make that snapshot's total negative. The upgrade stops instead of clamping.
var ErrStakeCorrectionUnderflow = errors.New("stake correction underflow")

// MigrateStore appends one correction snapshot at the upgrade height for every
// reporter whose newest stored stake still holds a selector it should not.
// Each corrected reporter is flagged so the next report recalculates live stake.
// Older snapshot rows and report rows are left in place. It does not walk
// live delegations and does not call snapshotReporterStakeNow.
func MigrateStore(ctx context.Context, storeService store.KVStoreService, cdc codec.BinaryCodec) error {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	if sdkCtx.BlockHeight() < 0 {
		return fmt.Errorf("negative block height %d", sdkCtx.BlockHeight())
	}
	upgradeHeight := uint64(sdkCtx.BlockHeight())

	s := newStores(storeService, cdc)
	planned, err := planCorrections(ctx, s, upgradeHeight)
	if err != nil {
		return err
	}
	return applyCorrections(ctx, s, upgradeHeight, planned)
}

type moduleStores struct {
	stake         collections.Map[collections.Triple[[]byte, uint64, uint64], types.DelegationsAmounts]
	versions      collections.Sequence
	reportByBlock collections.Map[collections.Triple[[]byte, uint64, []byte], types.DelegationsAmounts]
	report        collections.Map[collections.Pair[[]byte, collections.Pair[[]byte, uint64]], types.DelegationsAmounts]
	selectors     collections.Map[[]byte, types.Selection]
	pending       collections.Map[collections.Pair[[]byte, []byte], types.PendingSwitchEntry]
	reporters     collections.Map[[]byte, types.OracleReporter]
	periods       collections.Map[[]byte, types.PeriodRewardData]
	queue         collections.Map[uint64, types.DistributionQueueItem]
	queueCounter  collections.Item[types.DistributionQueueCounter]
	stakeRecalc   collections.Map[[]byte, bool]
}

func newStores(storeService store.KVStoreService, cdc codec.BinaryCodec) moduleStores {
	sb := collections.NewSchemaBuilder(storeService)
	amounts := codec.CollValue[types.DelegationsAmounts](cdc)
	return moduleStores{
		stake: collections.NewMap(
			sb, types.StakeSnapshotPrefix, "stake_snapshots",
			collections.TripleKeyCodec(collections.BytesKey, collections.Uint64Key, collections.Uint64Key),
			amounts,
		),
		versions: collections.NewSequence(sb, types.StakeSnapshotVersionPrefix, "stake_snapshot_version"),
		reportByBlock: collections.NewMap(
			sb, types.ReportByBlockPrefix, "report_by_block",
			collections.TripleKeyCodec(collections.BytesKey, collections.Uint64Key, collections.BytesKey),
			amounts,
		),
		report: collections.NewMap(
			sb, types.ReporterPrefix, "report",
			collections.PairKeyCodec(collections.BytesKey, collections.PairKeyCodec(collections.BytesKey, collections.Uint64Key)),
			amounts,
		),
		selectors: collections.NewMap(
			sb, types.SelectorsKey, "selectors",
			collections.BytesKey, codec.CollValue[types.Selection](cdc),
		),
		pending: collections.NewMap(
			sb, types.OutgoingPendingSwitchPrefix, "outgoing_pending_switch",
			collections.PairKeyCodec(collections.BytesKey, collections.BytesKey),
			codec.CollValue[types.PendingSwitchEntry](cdc),
		),
		reporters: collections.NewMap(
			sb, types.ReportersKey, "reporters",
			collections.BytesKey, codec.CollValue[types.OracleReporter](cdc),
		),
		periods: collections.NewMap(
			sb, types.ReporterPeriodDataPrefix, "reporter_period_data",
			collections.BytesKey, codec.CollValue[types.PeriodRewardData](cdc),
		),
		queue: collections.NewMap(
			sb, types.DistributionQueuePrefix, "distribution_queue",
			collections.Uint64Key, codec.CollValue[types.DistributionQueueItem](cdc),
		),
		queueCounter: collections.NewItem(
			sb, types.DistributionQueueCounterPrefix, "distribution_queue_counter",
			codec.CollValue[types.DistributionQueueCounter](cdc),
		),
		stakeRecalc: collections.NewMap(
			sb, types.StakeRecalcFlagPrefix, "stake_recalc_flag",
			collections.BytesKey, collections.BoolValue,
		),
	}
}

type snapSource uint8

const (
	sourceStake snapSource = iota + 1
	sourceReportByBlock
	sourceLegacy
)

// candidate is one reporter's newest stored stake at or before the upgrade.
// A versioned snapshot wins over ReportByBlock, which wins over a legacy Report.
type candidate struct {
	amounts types.DelegationsAmounts
	block   uint64
	version uint64
	query   []byte
	source  snapSource
}

type plannedCorrection struct {
	reporter   []byte
	amounts    types.DelegationsAmounts
	minVersion uint64
}

func planCorrections(ctx context.Context, s moduleStores, upgradeHeight uint64) ([]plannedCorrection, error) {
	selectors, err := loadSelectors(ctx, s.selectors)
	if err != nil {
		return nil, err
	}
	pending, err := loadPendingSelectors(ctx, s.pending)
	if err != nil {
		return nil, err
	}
	newest, err := loadNewest(ctx, s, upgradeHeight)
	if err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(newest))
	for id := range newest {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	planned := make([]plannedCorrection, 0)
	for _, id := range ids {
		reporter := []byte(id)
		cur := newest[id]
		corrected, changed, err := correctSnapshot(cur.amounts, func(delegator []byte) bool {
			return keepOrigin(reporter, delegator, selectors, pending)
		})
		if err != nil {
			return nil, fmt.Errorf("%w: reporter %s", err, sdk.AccAddress(reporter))
		}
		if !changed {
			continue
		}
		var minVersion uint64
		if cur.source == sourceStake && cur.block == upgradeHeight {
			minVersion = cur.version
		}
		planned = append(planned, plannedCorrection{
			reporter:   reporter,
			amounts:    corrected,
			minVersion: minVersion,
		})
	}
	return planned, nil
}

func applyCorrections(ctx context.Context, s moduleStores, upgradeHeight uint64, planned []plannedCorrection) error {
	for _, row := range planned {
		version, err := nextSnapshotVersion(ctx, s.versions, row.minVersion)
		if err != nil {
			return err
		}
		if err := s.stake.Set(ctx, collections.Join3(row.reporter, upgradeHeight, version), row.amounts); err != nil {
			return err
		}
		if err := updatePeriod(ctx, s, row.reporter, row.amounts); err != nil {
			return err
		}
		// Dispute voting reads the correction snapshot. The next report must still
		// walk live stake, even when the last validator-set update is older than
		// this upgrade height. Flag a missing reporter row too: the snapshot was
		// written, and a later report cannot happen without that row.
		if err := s.stakeRecalc.Set(ctx, row.reporter, true); err != nil {
			return err
		}
	}
	return nil
}

func loadSelectors(ctx context.Context, selectors collections.Map[[]byte, types.Selection]) (map[string][]byte, error) {
	out := make(map[string][]byte)
	err := selectors.Walk(ctx, nil, func(key []byte, value types.Selection) (bool, error) {
		out[string(key)] = bytes.Clone(value.Reporter)
		return false, nil
	})
	return out, err
}

func loadPendingSelectors(ctx context.Context, pending collections.Map[collections.Pair[[]byte, []byte], types.PendingSwitchEntry]) (map[string]struct{}, error) {
	out := make(map[string]struct{})
	err := pending.Walk(ctx, nil, func(key collections.Pair[[]byte, []byte], _ types.PendingSwitchEntry) (bool, error) {
		out[string(key.K2())] = struct{}{}
		return false, nil
	})
	return out, err
}

func loadNewest(ctx context.Context, s moduleStores, upgradeHeight uint64) (map[string]candidate, error) {
	newest := make(map[string]candidate)
	err := s.stake.Walk(ctx, nil, func(key collections.Triple[[]byte, uint64, uint64], value types.DelegationsAmounts) (bool, error) {
		block, version := key.K2(), key.K3()
		if block > upgradeHeight {
			return false, nil
		}
		id := string(key.K1())
		cur, ok := newest[id]
		if ok && !takeStake(block, version, cur) {
			return false, nil
		}
		newest[id] = candidate{amounts: value, block: block, version: version, source: sourceStake}
		return false, nil
	})
	if err != nil {
		return nil, err
	}

	err = s.reportByBlock.Walk(ctx, nil, func(key collections.Triple[[]byte, uint64, []byte], value types.DelegationsAmounts) (bool, error) {
		block := key.K2()
		if block > upgradeHeight {
			return false, nil
		}
		id := string(key.K1())
		if cur, ok := newest[id]; ok && cur.source == sourceStake {
			return false, nil
		}
		query := key.K3()
		cur, ok := newest[id]
		if ok && !takeReport(block, query, cur) {
			return false, nil
		}
		newest[id] = candidate{amounts: value, block: block, query: bytes.Clone(query), source: sourceReportByBlock}
		return false, nil
	})
	if err != nil {
		return nil, err
	}

	err = s.report.Walk(ctx, nil, func(key collections.Pair[[]byte, collections.Pair[[]byte, uint64]], value types.DelegationsAmounts) (bool, error) {
		reporter, block := key.K2().K1(), key.K2().K2()
		if block > upgradeHeight {
			return false, nil
		}
		id := string(reporter)
		if cur, ok := newest[id]; ok && cur.source != sourceLegacy {
			return false, nil
		}
		query := key.K1()
		cur, ok := newest[id]
		if ok && !takeReport(block, query, cur) {
			return false, nil
		}
		newest[id] = candidate{amounts: value, block: block, query: bytes.Clone(query), source: sourceLegacy}
		return false, nil
	})
	return newest, err
}

func takeStake(block, version uint64, cur candidate) bool {
	if block != cur.block {
		return block > cur.block
	}
	return version > cur.version
}

func takeReport(block uint64, query []byte, cur candidate) bool {
	if block != cur.block {
		return block > cur.block
	}
	return bytes.Compare(query, cur.query) > 0
}

// keepOrigin reports whether this origin stays on reporter.
// A missing selector row is removed. An open outgoing pending switch is removed
// from every reporter. Otherwise the origin stays only on Selection.Reporter.
func keepOrigin(reporter, delegator []byte, selectors map[string][]byte, pending map[string]struct{}) bool {
	live, ok := selectors[string(delegator)]
	if !ok {
		return false
	}
	if _, leaving := pending[string(delegator)]; leaving {
		return false
	}
	return bytes.Equal(live, reporter)
}

func correctSnapshot(snap types.DelegationsAmounts, keep func([]byte) bool) (types.DelegationsAmounts, bool, error) {
	kept := make([]*types.TokenOriginInfo, 0, len(snap.TokenOrigins))
	total := snap.Total
	changed := false
	for _, origin := range snap.TokenOrigins {
		if origin == nil || keep(origin.DelegatorAddress) {
			kept = append(kept, origin)
			continue
		}
		changed = true
		next, err := subtractPositive(total, origin.Amount)
		if err != nil {
			return types.DelegationsAmounts{}, false, err
		}
		total = next
	}
	if !changed {
		return snap, false, nil
	}
	if total.IsNil() {
		total = math.ZeroInt()
	}
	return types.DelegationsAmounts{TokenOrigins: kept, Total: total}, true, nil
}

func subtractPositive(total, amount math.Int) (math.Int, error) {
	if amount.IsNil() || !amount.IsPositive() {
		return total, nil
	}
	if total.IsNil() {
		return math.Int{}, fmt.Errorf("%w: total is unset and cannot subtract %s", ErrStakeCorrectionUnderflow, amount)
	}
	next, err := total.SafeSub(amount)
	if err != nil {
		return math.Int{}, fmt.Errorf("%w: %w", ErrStakeCorrectionUnderflow, err)
	}
	if next.IsNegative() {
		return math.Int{}, fmt.Errorf("%w: total %s cannot subtract %s", ErrStakeCorrectionUnderflow, total, amount)
	}
	if next.IsZero() {
		return math.ZeroInt(), nil
	}
	return next, nil
}

// nextSnapshotVersion returns a version that sorts after any snapshot already
// stored at the upgrade height. Version zero stays reserved for pre-version reports.
func nextSnapshotVersion(ctx context.Context, versions collections.Sequence, minAfter uint64) (uint64, error) {
	seq, err := versions.Next(ctx)
	if err != nil {
		return 0, err
	}
	ver := seq + 1
	if minAfter >= ver {
		ver = minAfter + 1
		if err := versions.Set(ctx, ver); err != nil {
			return 0, err
		}
	}
	return ver, nil
}

func updatePeriod(ctx context.Context, s moduleStores, reporter []byte, corrected types.DelegationsAmounts) error {
	prev, err := s.periods.Get(ctx, reporter)
	missing := errors.Is(err, collections.ErrNotFound)
	if err != nil && !missing {
		return err
	}
	if !missing && rewardPositive(prev.RewardAmount) {
		if err := queueReward(ctx, s, reporter, prev); err != nil {
			return err
		}
	}
	exists, err := s.reporters.Has(ctx, reporter)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	shares := sharesFromOrigins(corrected.TokenOrigins)
	total := corrected.Total
	if total.IsNil() {
		total = math.ZeroInt()
	}
	return s.periods.Set(ctx, reporter, types.PeriodRewardData{
		Selectors:    shares,
		Total:        total,
		RewardAmount: math.LegacyZeroDec(),
		Hash:         periodHash(shares, total),
	})
}

func rewardPositive(amount math.LegacyDec) bool {
	return !amount.IsNil() && amount.IsPositive()
}

func queueReward(ctx context.Context, s moduleStores, reporter []byte, data types.PeriodRewardData) error {
	counter, err := s.queueCounter.Get(ctx)
	if err != nil {
		if !errors.Is(err, collections.ErrNotFound) {
			return err
		}
		counter = types.DistributionQueueCounter{}
	}
	item := types.DistributionQueueItem{
		Reporter:     bytes.Clone(reporter),
		Selectors:    data.Selectors,
		Total:        data.Total,
		RewardAmount: data.RewardAmount,
	}
	if err := s.queue.Set(ctx, counter.Tail, item); err != nil {
		return err
	}
	counter.Tail++
	return s.queueCounter.Set(ctx, counter)
}

func sharesFromOrigins(origins []*types.TokenOriginInfo) []*types.SelectorShare {
	shares := make([]*types.SelectorShare, 0)
	pos := make(map[string]int, len(origins))
	for _, origin := range origins {
		if origin == nil || origin.Amount.IsNil() || !origin.Amount.IsPositive() {
			continue
		}
		key := string(origin.DelegatorAddress)
		if i, ok := pos[key]; ok {
			shares[i].Amount = shares[i].Amount.Add(origin.Amount)
			continue
		}
		pos[key] = len(shares)
		shares = append(shares, &types.SelectorShare{
			SelectorAddress: origin.DelegatorAddress,
			Amount:          origin.Amount,
		})
	}
	return shares
}

// periodHash matches the hash getReporterStake writes for selector shares.
func periodHash(shares []*types.SelectorShare, total math.Int) []byte {
	hasher := sha256.New()
	for _, share := range shares {
		if share == nil || share.Amount.IsNil() || !share.Amount.IsPositive() {
			continue
		}
		hasher.Write(share.SelectorAddress)
		hasher.Write(share.Amount.BigInt().Bytes())
	}
	if total.IsNil() {
		total = math.ZeroInt()
	}
	hasher.Write(total.BigInt().Bytes())
	return hasher.Sum(nil)
}
