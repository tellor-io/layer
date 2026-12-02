package v6_2_0

import (
	"context"
	"fmt"

	disputekeeper "github.com/tellor-io/layer/x/dispute/keeper"
	disputetypes "github.com/tellor-io/layer/x/dispute/types"

	upgradetypes "cosmossdk.io/x/upgrade/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
)

// Upgrade to v6.2.0: stake snapshots are numbered so the newest always wins, and each report records which one backed it.
// The upgrade also initializes the round-one payer limit for new disputes.
func CreateUpgradeHandler(
	mm *module.Manager,
	configurator module.Configurator,
	dk disputekeeper.Keeper,
) upgradetypes.UpgradeHandler {
	return func(ctx context.Context, _ upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
		sdkCtx := sdk.UnwrapSDKContext(ctx)
		sdkCtx.Logger().Info(fmt.Sprintf("Running %s Upgrade...", UpgradeName))

		vm, err := mm.RunMigrations(ctx, configurator, vm)
		if err != nil {
			return vm, err
		}
		params, err := dk.Params.Get(ctx)
		if err != nil {
			return vm, fmt.Errorf("read dispute params: %w", err)
		}
		if params.MaxRoundOnePayers != 0 {
			return vm, params.Validate()
		}
		params.MaxRoundOnePayers = disputetypes.DefaultMaxRoundOnePayers
		return vm, dk.Params.Set(ctx, params)
	}
}
