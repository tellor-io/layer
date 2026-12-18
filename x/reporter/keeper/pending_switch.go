package keeper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// applyReadyPendingSwitchesForReporter finalizes any pending switches involving
// this reporter that are strictly past unlock_block. It is invoked at the start
// of ReporterStake so MsgSubmitValue triggers handoffs without a BeginBlocker.
// A single ReporterPendingSwitchHead Get is used to short-circuit when nothing
// could be ready at the current height.
func (k Keeper) applyReadyPendingSwitchesForReporter(ctx context.Context, repAddr sdk.AccAddress) error {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	h := uint64(sdkCtx.BlockHeight())

	head, err := k.ReporterPendingSwitchHeads.Get(ctx, repAddr.Bytes())
	if err != nil {
		if errors.Is(err, collections.ErrNotFound) {
			return nil
		}
		return err
	}

	outReady := head.OutgoingCount > 0 && h > head.OutgoingMinUnlock
	inReady := head.IncomingCount > 0 && h > head.IncomingMinUnlock
	if !outReady && !inReady {
		return nil
	}

	if outReady {
		if err := k.applyReadyOutgoingPendingForReporter(ctx, repAddr.Bytes(), h); err != nil {
			return err
		}
	}
	if inReady {
		if err := k.applyReadyIncomingPendingForReporter(ctx, repAddr.Bytes(), h); err != nil {
			return err
		}
	}
	return nil
}

func (k Keeper) applyReadyOutgoingPendingForReporter(ctx context.Context, from []byte, h uint64) error {
	rng := collections.NewPrefixedPairRange[[]byte, []byte](from)
	iter, err := k.OutgoingPendingSwitches.Iterate(ctx, rng)
	if err != nil {
		return err
	}
	defer iter.Close()

	var keys []collections.Pair[[]byte, []byte]
	for ; iter.Valid(); iter.Next() {
		pk, err := iter.Key()
		if err != nil {
			return err
		}
		val, err := iter.Value()
		if err != nil {
			return err
		}
		if val.UnlockBlock < h {
			keys = append(keys, pk)
		}
	}
	for _, pk := range keys {
		if err := k.finalizePendingSwitch(ctx, pk.K1(), pk.K2()); err != nil {
			return err
		}
	}
	return nil
}

func (k Keeper) applyReadyIncomingPendingForReporter(ctx context.Context, to []byte, h uint64) error {
	rng := collections.NewPrefixedPairRange[[]byte, []byte](to)
	iter, err := k.IncomingPendingSwitchIdx.Iterate(ctx, rng)
	if err != nil {
		return err
	}
	defer iter.Close()

	var keys []collections.Pair[[]byte, []byte]
	for ; iter.Valid(); iter.Next() {
		pk, err := iter.Key()
		if err != nil {
			return err
		}
		from, err := iter.Value()
		if err != nil {
			return err
		}
		outK := collections.Join(from, pk.K2())
		val, err := k.OutgoingPendingSwitches.Get(ctx, outK)
		if err != nil {
			if errors.Is(err, collections.ErrNotFound) {
				continue
			}
			return err
		}
		if val.UnlockBlock < h {
			keys = append(keys, outK)
		}
	}
	for _, outK := range keys {
		if err := k.finalizePendingSwitch(ctx, outK.K1(), outK.K2()); err != nil {
			return err
		}
	}
	return nil
}

func (k Keeper) finalizePendingSwitch(ctx context.Context, from, selector []byte) error {
	outK := collections.Join(from, selector)
	entry, err := k.OutgoingPendingSwitches.Get(ctx, outK)
	if err != nil {
		if errors.Is(err, collections.ErrNotFound) {
			return nil
		}
		return err
	}
	to := entry.ToReporter
	inK := collections.Join(to, selector)

	sel, err := k.Selectors.Get(ctx, selector)
	if err != nil {
		if errors.Is(err, collections.ErrNotFound) {
			if err := k.cancelOpenSelectorSwitch(ctx, selector, from); err != nil {
				return err
			}
			return k.removeOutgoingPendingSwitch(ctx, from, selector, to)
		}
		return err
	}
	if !bytes.Equal(sel.Reporter, from) {
		if err := k.cancelOpenSelectorSwitch(ctx, selector, from); err != nil {
			return err
		}
		return k.removeOutgoingPendingSwitch(ctx, from, selector, to)
	}

	hasTo, err := k.Reporters.Has(ctx, to)
	if err != nil {
		return err
	}
	targetDemoting := false
	if hasTo {
		targetDemoting, err = k.hasPendingSelfDemotion(ctx, to)
		if err != nil {
			return err
		}
	}
	if !hasTo || targetDemoting {
		// Target is gone or mid self-demotion: drop the pending row, leave Selection
		// on from, and clear the switch lock so the selector is not serving a
		// cooldown for a handoff that never happened.
		return k.dropPendingSwitchLeaveSelection(ctx, from, selector, to, sel)
	}

	sel.Reporter = append([]byte(nil), to...)
	sel.SwitchOutLockedUntilBlock = 0
	if err := k.Selectors.Set(ctx, selector, sel); err != nil {
		return err
	}
	if err := k.recordSelectorSwitchCompleted(ctx, selector, from); err != nil {
		return err
	}
	if err := k.OutgoingPendingSwitches.Remove(ctx, outK); err != nil && !errors.Is(err, collections.ErrNotFound) {
		return err
	}
	if err := k.IncomingPendingSwitchIdx.Remove(ctx, inK); err != nil && !errors.Is(err, collections.ErrNotFound) {
		return err
	}
	if err := k.recomputeReporterPendingSwitchHead(ctx, from); err != nil {
		return err
	}
	if err := k.recomputeReporterPendingSwitchHead(ctx, to); err != nil {
		return err
	}

	// Self-demotion: cancel in-flight joins to this reporter (selectors stay on
	// their current Selection.Reporter), settle tip period, then delete the row.
	if bytes.Equal(from, selector) {
		if err := k.cancelIncomingPendingSwitchesOnSelfDemotion(ctx, from); err != nil {
			return err
		}
		if err := k.SettleReporter(ctx, sdk.AccAddress(from)); err != nil {
			return err
		}
		if err := k.removeReporter(ctx, from); err != nil {
			return err
		}
		if err := k.ReporterPeriodData.Remove(ctx, from); err != nil && !errors.Is(err, collections.ErrNotFound) {
			return err
		}
	}

	// Scheduling already wrote the outgoing snapshot. A delegation or lock during
	// the pending window sets StakeRecalcFlag, and this call leaves that flag as
	// it found it. The destination flag makes the report that just finalized the
	// switch include the arriving selector: needsStakeRecalc runs after this.
	// Self-demotion has already snapshotted the reporters whose joins were
	// cancelled and deleted this reporter.
	return k.FlagStakeRecalc(ctx, sdk.AccAddress(to))
}

// cancelIncomingPendingSwitchesOnSelfDemotion drops every pending switch targeting
// demoting. Selection.Reporter is left on the outgoing reporter; SwitchOutLockedUntilBlock
// is cleared so selectors can re-schedule immediately. After every pending row is
// gone, each distinct outgoing reporter the selector still points at is snapshotted
// once. A deleted selector, a selection that no longer names that reporter, and a
// missing reporter row do not snapshot. Emits one event per cancel for alerts.
func (k Keeper) cancelIncomingPendingSwitchesOnSelfDemotion(ctx context.Context, demoting []byte) error {
	rng := collections.NewPrefixedPairRange[[]byte, []byte](demoting)
	iter, err := k.IncomingPendingSwitchIdx.Iterate(ctx, rng)
	if err != nil {
		return err
	}

	type cancel struct {
		from, selector []byte
		unlockBlock    uint64
	}
	var cancels []cancel
	for ; iter.Valid(); iter.Next() {
		pk, err := iter.Key()
		if err != nil {
			iter.Close()
			return err
		}
		from, err := iter.Value()
		if err != nil {
			iter.Close()
			return err
		}
		selector := pk.K2()
		entry, err := k.OutgoingPendingSwitches.Get(ctx, collections.Join(from, selector))
		if err != nil {
			if errors.Is(err, collections.ErrNotFound) {
				continue
			}
			iter.Close()
			return err
		}
		cancels = append(cancels, cancel{from: from, selector: selector, unlockBlock: entry.UnlockBlock})
	}
	if err := iter.Close(); err != nil {
		return err
	}

	sdkCtx := sdk.UnwrapSDKContext(ctx)
	var restore [][]byte
	seen := make(map[string]struct{})
	for _, c := range cancels {
		if err := k.cancelOpenSelectorSwitch(ctx, c.selector, c.from); err != nil {
			return err
		}
		if err := k.removeOutgoingPendingSwitch(ctx, c.from, c.selector, demoting); err != nil {
			return err
		}
		sel, err := k.Selectors.Get(ctx, c.selector)
		if err != nil {
			if errors.Is(err, collections.ErrNotFound) {
				continue
			}
			return err
		}
		if sel.SwitchOutLockedUntilBlock != 0 {
			sel.SwitchOutLockedUntilBlock = 0
			if err := k.Selectors.Set(ctx, c.selector, sel); err != nil {
				return err
			}
		}
		// Snapshot only when this selector is still on the reporter being restored.
		// Other departures from that reporter stay pending and the walk skips them.
		if bytes.Equal(sel.Reporter, c.from) {
			if _, ok := seen[string(c.from)]; !ok {
				seen[string(c.from)] = struct{}{}
				restore = append(restore, append([]byte(nil), c.from...))
			}
		}
		sdkCtx.EventManager().EmitEvent(sdk.NewEvent(
			"pending_switch_canceled_self_demotion",
			sdk.NewAttribute("selector", sdk.AccAddress(c.selector).String()),
			sdk.NewAttribute("from_reporter", sdk.AccAddress(c.from).String()),
			sdk.NewAttribute("canceled_to_reporter", sdk.AccAddress(demoting).String()),
			sdk.NewAttribute("unlock_block", strconv.FormatUint(c.unlockBlock, 10)),
		))
	}
	for _, from := range restore {
		if err := k.snapshotReporterIfPresent(ctx, from); err != nil {
			return err
		}
	}
	return nil
}

// dropPendingSwitchLeaveSelection removes a scheduled switch whose target is gone
// or mid self-demotion. Selection stays on from and SwitchOutLockedUntilBlock is
// cleared. from is then snapshotted so current eligible stake counts again. A
// missing reporter row skips that snapshot and the drop still succeeds.
func (k Keeper) dropPendingSwitchLeaveSelection(ctx context.Context, from, selector, to []byte, sel types.Selection) error {
	if err := k.cancelOpenSelectorSwitch(ctx, selector, from); err != nil {
		return err
	}
	if err := k.removeOutgoingPendingSwitch(ctx, from, selector, to); err != nil {
		return err
	}
	if sel.SwitchOutLockedUntilBlock != 0 {
		sel.SwitchOutLockedUntilBlock = 0
		if err := k.Selectors.Set(ctx, selector, sel); err != nil {
			return err
		}
	}
	return k.snapshotReporterIfPresent(ctx, from)
}

// snapshotReporterIfPresent appends current stake when the reporter row exists.
// A missing row leaves the stored snapshot and StakeRecalcFlag unchanged.
func (k Keeper) snapshotReporterIfPresent(ctx context.Context, rep []byte) error {
	has, err := k.Reporters.Has(ctx, rep)
	if err != nil {
		return err
	}
	if !has {
		return nil
	}
	return k.snapshotReporterStakeNow(ctx, sdk.AccAddress(rep))
}

// removeOutgoingPendingSwitch deletes a scheduled switch (from, selector) → oldTo
// and refreshes heads. Does not change Selection.
func (k Keeper) removeOutgoingPendingSwitch(ctx context.Context, from, selector, oldTo []byte) error {
	outK := collections.Join(from, selector)
	inK := collections.Join(oldTo, selector)
	if err := k.OutgoingPendingSwitches.Remove(ctx, outK); err != nil && !errors.Is(err, collections.ErrNotFound) {
		return err
	}
	if err := k.IncomingPendingSwitchIdx.Remove(ctx, inK); err != nil && !errors.Is(err, collections.ErrNotFound) {
		return err
	}
	if err := k.recomputeReporterPendingSwitchHead(ctx, from); err != nil {
		return err
	}
	return k.recomputeReporterPendingSwitchHead(ctx, oldTo)
}

func (k Keeper) recomputeReporterPendingSwitchHead(ctx context.Context, rep []byte) error {
	var head types.ReporterPendingSwitchHead

	outRng := collections.NewPrefixedPairRange[[]byte, []byte](rep)
	outIter, err := k.OutgoingPendingSwitches.Iterate(ctx, outRng)
	if err != nil {
		return err
	}
	var outMin uint64
	var outCnt uint32
	firstOut := true
	for ; outIter.Valid(); outIter.Next() {
		val, err := outIter.Value()
		if err != nil {
			outIter.Close()
			return err
		}
		outCnt++
		if firstOut || val.UnlockBlock < outMin {
			outMin = val.UnlockBlock
			firstOut = false
		}
	}
	outIter.Close()
	head.OutgoingCount = outCnt
	head.OutgoingMinUnlock = outMin

	inRng := collections.NewPrefixedPairRange[[]byte, []byte](rep)
	inIter, err := k.IncomingPendingSwitchIdx.Iterate(ctx, inRng)
	if err != nil {
		return err
	}
	var inMin uint64
	var inCnt uint32
	firstIn := true
	for ; inIter.Valid(); inIter.Next() {
		pk, err := inIter.Key()
		if err != nil {
			inIter.Close()
			return err
		}
		from, err := inIter.Value()
		if err != nil {
			inIter.Close()
			return err
		}
		ev, err := k.OutgoingPendingSwitches.Get(ctx, collections.Join(from, pk.K2()))
		if err != nil {
			if errors.Is(err, collections.ErrNotFound) {
				continue
			}
			inIter.Close()
			return err
		}
		inCnt++
		if firstIn || ev.UnlockBlock < inMin {
			inMin = ev.UnlockBlock
			firstIn = false
		}
	}
	inIter.Close()
	head.IncomingCount = inCnt
	head.IncomingMinUnlock = inMin

	if head.OutgoingCount == 0 && head.IncomingCount == 0 {
		return k.ReporterPendingSwitchHeads.Remove(ctx, rep)
	}
	return k.ReporterPendingSwitchHeads.Set(ctx, rep, head)
}

// scheduleReporterSwitch stores a pending departure. The bool is true only when
// this call created that departure. A same-target resend and a destination
// retarget return false and do not open a new history row.
func (k Keeper) scheduleReporterSwitch(
	ctx context.Context,
	selectorAddr sdk.AccAddress,
	selection *types.Selection,
	prevReporter, newReporter sdk.AccAddress,
) (bool, error) {
	if k.oracleKeeper == nil {
		return false, errors.New("oracle keeper not configured")
	}
	params, err := k.Params.Get(ctx)
	if err != nil {
		return false, err
	}
	maxP := params.MaxPendingSwitchesPerReporter
	if maxP == 0 {
		maxP = types.DefaultMaxPendingSwitchesPerReporter
	}

	outK := collections.Join(prevReporter.Bytes(), selectorAddr.Bytes())
	existing, err := k.OutgoingPendingSwitches.Get(ctx, outK)
	wasReplace := err == nil
	if err != nil && !errors.Is(err, collections.ErrNotFound) {
		return false, err
	}
	if wasReplace {
		if bytes.Equal(existing.ToReporter, newReporter.Bytes()) {
			return false, nil
		}
		if err := k.removeOutgoingPendingSwitch(ctx, prevReporter.Bytes(), selectorAddr.Bytes(), existing.ToReporter); err != nil {
			return false, err
		}
	}

	if !wasReplace {
		prevHead, _ := k.reporterPendingSwitchHeadOrZero(ctx, prevReporter.Bytes())
		if uint64(prevHead.OutgoingCount) >= maxP {
			return false, errors.New("outgoing reporter has reached max pending reporter switches")
		}
	}

	newHead, _ := k.reporterPendingSwitchHeadOrZero(ctx, newReporter.Bytes())
	if uint64(newHead.IncomingCount) >= maxP {
		return false, errors.New("target reporter has reached max pending incoming reporter switches")
	}

	var unlockBlock uint64
	if wasReplace {
		unlockBlock = existing.UnlockBlock
	} else {
		unlockBlock, err = k.oracleKeeper.GetMaxOpenCommitmentForReporter(ctx, prevReporter.Bytes())
		if err != nil {
			return false, err
		}
	}

	entry := types.PendingSwitchEntry{
		ToReporter:  newReporter.Bytes(),
		UnlockBlock: unlockBlock,
	}
	if err := k.OutgoingPendingSwitches.Set(ctx, outK, entry); err != nil {
		return false, err
	}
	inK := collections.Join(newReporter.Bytes(), selectorAddr.Bytes())
	if err := k.IncomingPendingSwitchIdx.Set(ctx, inK, prevReporter.Bytes()); err != nil {
		return false, err
	}

	if err := k.mergeReporterPendingSwitchHeadOutgoingAdd(ctx, prevReporter.Bytes(), unlockBlock); err != nil {
		return false, err
	}
	if err := k.mergeReporterPendingSwitchHeadIncomingAdd(ctx, newReporter.Bytes(), unlockBlock); err != nil {
		return false, err
	}

	selection.SwitchOutLockedUntilBlock = unlockBlock
	if err := k.Selectors.Set(ctx, selectorAddr.Bytes(), *selection); err != nil {
		return false, err
	}
	// A replaced target is the same departure: keep the open history row.
	if !wasReplace {
		if err := k.recordSelectorSwitchBegan(ctx, selectorAddr.Bytes(), prevReporter.Bytes()); err != nil {
			return false, err
		}
	}
	if wasReplace {
		// The selector stays excluded from the outgoing reporter. Flag the
		// reporter that is no longer the destination; the message flags the new one.
		return false, k.FlagStakeRecalc(ctx, sdk.AccAddress(existing.ToReporter))
	}
	return true, nil
}

// snapshotCreatedDeparture appends the outgoing reporter's stake when this call
// created the pending departure. A missing Reporters row skips the write and
// leaves that address's StakeRecalcFlag unchanged.
func (k Keeper) snapshotCreatedDeparture(ctx context.Context, created bool, prevReporter sdk.AccAddress) error {
	if !created {
		return nil
	}
	has, err := k.Reporters.Has(ctx, prevReporter.Bytes())
	if err != nil {
		return err
	}
	if !has {
		return nil
	}
	return k.snapshotReporterStakeNow(ctx, prevReporter)
}

func (k Keeper) reporterPendingSwitchHeadOrZero(ctx context.Context, rep []byte) (types.ReporterPendingSwitchHead, error) {
	h, err := k.ReporterPendingSwitchHeads.Get(ctx, rep)
	if err != nil {
		if errors.Is(err, collections.ErrNotFound) {
			return types.ReporterPendingSwitchHead{}, nil
		}
		return types.ReporterPendingSwitchHead{}, err
	}
	return h, nil
}

func (k Keeper) mergeReporterPendingSwitchHeadOutgoingAdd(ctx context.Context, rep []byte, unlock uint64) error {
	head, err := k.reporterPendingSwitchHeadOrZero(ctx, rep)
	if err != nil {
		return err
	}
	head.OutgoingCount++
	if head.OutgoingCount == 1 || unlock < head.OutgoingMinUnlock {
		head.OutgoingMinUnlock = unlock
	}
	return k.ReporterPendingSwitchHeads.Set(ctx, rep, head)
}

func (k Keeper) mergeReporterPendingSwitchHeadIncomingAdd(ctx context.Context, rep []byte, unlock uint64) error {
	head, err := k.reporterPendingSwitchHeadOrZero(ctx, rep)
	if err != nil {
		return err
	}
	head.IncomingCount++
	if head.IncomingCount == 1 || unlock < head.IncomingMinUnlock {
		head.IncomingMinUnlock = unlock
	}
	return k.ReporterPendingSwitchHeads.Set(ctx, rep, head)
}

// hasOutgoingPendingSwitch returns true if selector has a scheduled switch away
// from repAddr (stake must not count toward that reporter).
func (k Keeper) hasOutgoingPendingSwitch(ctx context.Context, repAddr, selectorAddr []byte) (bool, error) {
	return k.OutgoingPendingSwitches.Has(ctx, collections.Join(repAddr, selectorAddr))
}

// hasPendingSelfDemotion returns true when the reporter address itself has an
// outgoing pending switch (from == selector == reporter), i.e. self-demotion in flight.
func (k Keeper) hasPendingSelfDemotion(ctx context.Context, repAddr []byte) (bool, error) {
	return k.hasOutgoingPendingSwitch(ctx, repAddr, repAddr)
}

// errIfPendingSelfDemotion returns ErrReporterSelfDemoting when repAddr has a
// self-demotion in flight. Callers that would otherwise finalize that demotion
// (ReporterStake / GetReporterStake) use this to fail fast instead of applying
// then hitting a not-found on the removed reporter row.
func (k Keeper) errIfPendingSelfDemotion(ctx context.Context, repAddr sdk.AccAddress) error {
	demoting, err := k.hasPendingSelfDemotion(ctx, repAddr.Bytes())
	if err != nil {
		return err
	}
	if demoting {
		return errorsmod.Wrapf(types.ErrReporterSelfDemoting, "reporter %s has a pending self-demotion", repAddr.String())
	}
	return nil
}

// maybeFinalizePendingSwitchForRemoveSelector applies a ready pending switch before
// RemoveSelector proceeds, or rejects removal while the handoff is still locked.
// Finalize uses the same height rule as ReporterStake: unlock_block < current height.
func (k Keeper) maybeFinalizePendingSwitchForRemoveSelector(
	ctx context.Context,
	selectorAddr sdk.AccAddress,
	selector *types.Selection,
	reporter *types.OracleReporter,
) error {
	from := selector.Reporter
	hasPending, err := k.hasOutgoingPendingSwitch(ctx, from, selectorAddr.Bytes())
	if err != nil {
		return err
	}
	if !hasPending {
		return nil
	}
	outK := collections.Join(from, selectorAddr.Bytes())
	entry, err := k.OutgoingPendingSwitches.Get(ctx, outK)
	if err != nil {
		return err
	}
	currentBlock := uint64(sdk.UnwrapSDKContext(ctx).BlockHeight())
	if currentBlock > entry.UnlockBlock {
		if err := k.finalizePendingSwitch(ctx, from, selectorAddr.Bytes()); err != nil {
			return err
		}
		*selector, err = k.Selectors.Get(ctx, selectorAddr.Bytes())
		if err != nil {
			return err
		}
		*reporter, err = k.Reporters.Get(ctx, selector.Reporter)
		return err
	}
	return fmt.Errorf(
		"selector cannot be removed while a reporter switch is pending (switch finalizes after block height %d)",
		entry.UnlockBlock,
	)
}

// pendingSwitchToReporter returns (true, toAddr) if there is a pending switch
// from prevReporter for this selector.
func (k Keeper) pendingSwitchToReporter(ctx context.Context, prevReporter, selectorAddr sdk.AccAddress) (bool, []byte, error) {
	outK := collections.Join(prevReporter.Bytes(), selectorAddr.Bytes())
	e, err := k.OutgoingPendingSwitches.Get(ctx, outK)
	if err != nil {
		if errors.Is(err, collections.ErrNotFound) {
			return false, nil, nil
		}
		return false, nil, err
	}
	return true, e.ToReporter, nil
}
