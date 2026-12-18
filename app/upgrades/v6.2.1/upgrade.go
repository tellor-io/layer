package v6_2_1

import (
	"context"
	"fmt"

	upgradetypes "cosmossdk.io/x/upgrade/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
)

/*
Upgrade to v6.2.1 includes (since v6.2.0):
  - Reporter: consensus version 2 appends one corrected stake snapshot at this
    block for each reporter whose newest stored stake still lists a selector it
    should not, and flags each corrected reporter so the next report
    recalculates live stake. Older snapshot rows stay in place. A dispute opened
    before this block keeps the snapshot it already reads.

No other custom state migration is required beyond RunMigrations.
StoreUpgrades stays empty.
*/

func CreateUpgradeHandler(
	mm *module.Manager,
	configurator module.Configurator,
) upgradetypes.UpgradeHandler {
	return func(ctx context.Context, _ upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
		sdkCtx := sdk.UnwrapSDKContext(ctx)
		sdkCtx.Logger().Info(fmt.Sprintf("Running %s Upgrade...", UpgradeName))

		return mm.RunMigrations(ctx, configurator, vm)
	}
}
