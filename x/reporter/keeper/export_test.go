package keeper

import (
	"context"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

func (k Keeper) MaxBondableAmountExported(
	ctx context.Context,
	delAddr sdk.AccAddress,
	validator stakingtypes.Validator,
	maxValidatorShare math.LegacyDec,
	maxReporterShare math.LegacyDec,
	projectedBondedDelta math.Int,
) (math.Int, error) {
	return k.maxBondableAmount(ctx, delAddr, validator, maxValidatorShare, maxReporterShare, projectedBondedDelta)
}

func (k Keeper) GetRedelegationPathExported(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) ([]sdk.ValAddress, error) {
	return k.getRedelegationPath(ctx, delAddr, valAddr)
}

func (k Keeper) CleanupOldStakeSnapshotsExported(ctx context.Context, reporter []byte) error {
	return k.cleanupOldStakeSnapshots(ctx, reporter)
}

func (k Keeper) SnapshotReporterStakeNow(ctx context.Context, reporter sdk.AccAddress) error {
	return k.snapshotReporterStakeNow(ctx, reporter)
}

func (k Keeper) RemoveReporterForTest(ctx context.Context, reporter []byte) error {
	return k.removeReporter(ctx, reporter)
}
