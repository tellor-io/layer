package keeper

import (
	"path/filepath"

	"github.com/spf13/viper"
	fork "github.com/tellor-io/layer/x/dispute/migrations/fork"
	"github.com/tellor-io/layer/x/dispute/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// Migrator is a struct for handling in-place store migrations.
type Migrator struct {
	keeper Keeper
}

// NewMigrator returns a new Migrator.
func NewMigrator(keeper Keeper) Migrator {
	return Migrator{keeper: keeper}
}

// Migrate1to2 sets the opening limit for future disputes. Existing disputes keep
// their original funding terms, identified by an absent payer-limit field.
func (m Migrator) Migrate1to2(ctx sdk.Context) error {
	params, err := m.keeper.Params.Get(ctx)
	if err != nil {
		return err
	}
	if params.MaxRoundOnePayers == 0 {
		params.MaxRoundOnePayers = types.DefaultMaxRoundOnePayers
		return m.keeper.Params.Set(ctx, params)
	}
	return params.Validate()
}

func (m Migrator) MigrateFork(ctx sdk.Context) error {
	homeDir := viper.GetString("home")
	if homeDir == "" {
		panic("homeDir is empty, please use --home flag")
	}
	pathToFile := filepath.Join(
		homeDir,
		"config",
	)

	return fork.MigrateStore(ctx,
		m.keeper.storeService,
		m.keeper.cdc,
		pathToFile,
	)
}
