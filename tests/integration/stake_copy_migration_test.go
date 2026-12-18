package integration_test

import (
	"bytes"

	v621 "github.com/tellor-io/layer/app/upgrades/v6.2.1"
	"github.com/tellor-io/layer/testutil/sample"
	reportertypes "github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
)

const stakeCopyUpgradeHeight int64 = 50

// TestStakeCopyCorrectionUpgrade runs the v6.2.1 handler the way a chain
// upgrading from v6.2.0 does: the stored reporter version is still 1.
// The correction is visible at the upgrade height. A read at an earlier height
// still sees the copy.
func (s *IntegrationTestSuite) TestStakeCopyCorrectionUpgrade() {
	ctx := s.Setup.Ctx.WithBlockHeight(stakeCopyUpgradeHeight)
	rk := s.Setup.Reporterkeeper

	silent := sample.AccAddressBytes()
	live := sample.AccAddressBytes()
	copied := sample.AccAddressBytes()
	val := sample.AccAddressBytes()
	for _, rep := range []sdk.AccAddress{silent, live} {
		s.NoError(rk.Reporters.Set(ctx, rep.Bytes(), reportertypes.NewReporter(reportertypes.DefaultMinCommissionRate, reportertypes.DefaultMinLoya, "reporter")))
		s.NoError(rk.Selectors.Set(ctx, rep.Bytes(), reportertypes.NewSelection(rep.Bytes(), 1)))
	}
	s.NoError(rk.Selectors.Set(ctx, copied.Bytes(), reportertypes.NewSelection(live.Bytes(), 1)))

	poisoned := reportertypes.DelegationsAmounts{
		Total: math.NewInt(101),
		TokenOrigins: []*reportertypes.TokenOriginInfo{
			{DelegatorAddress: silent.Bytes(), ValidatorAddress: val.Bytes(), Amount: math.NewInt(1)},
			{DelegatorAddress: copied.Bytes(), ValidatorAddress: val.Bytes(), Amount: math.NewInt(100)},
		},
	}
	own := reportertypes.DelegationsAmounts{
		Total: math.NewInt(1),
		TokenOrigins: []*reportertypes.TokenOriginInfo{
			{DelegatorAddress: live.Bytes(), ValidatorAddress: val.Bytes(), Amount: math.NewInt(1)},
		},
	}
	s.NoError(rk.StakeSnapshots.Set(ctx, collections.Join3(silent.Bytes(), uint64(10), uint64(1)), poisoned))
	s.NoError(rk.StakeSnapshots.Set(ctx, collections.Join3(live.Bytes(), uint64(10), uint64(1)), own))

	before, err := rk.GetReporterTokensAtBlock(ctx, silent.Bytes(), 10)
	s.NoError(err)
	s.Equal(math.NewInt(101), before)

	mm := s.Setup.App.ModuleManager
	handler := v621.CreateUpgradeHandler(mm, s.Setup.App.Configurator())
	from := module.VersionMap{}
	for name, version := range mm.GetVersionMap() {
		from[name] = version
	}
	// This binary's consensus version is already 2. v6.2.0 stored 1.
	from[reportertypes.ModuleName] = 1

	updated, err := handler(ctx, upgradetypes.Plan{Name: v621.UpgradeName}, from)
	s.NoError(err)
	s.Equal(uint64(2), updated[reportertypes.ModuleName])

	stored, err := rk.StakeSnapshots.Get(ctx, collections.Join3(silent.Bytes(), uint64(10), uint64(1)))
	s.NoError(err)
	s.Equal(poisoned.Total, stored.Total)
	s.Len(stored.TokenOrigins, 2)

	silentRows := s.stakeRows(ctx, silent.Bytes())
	s.Len(silentRows, 2)
	var corrected reportertypes.DelegationsAmounts
	var found bool
	for _, row := range silentRows {
		if row.block != uint64(stakeCopyUpgradeHeight) {
			continue
		}
		found = true
		corrected = row.amounts
	}
	s.True(found)
	s.Equal(math.NewInt(1), corrected.Total)
	s.Len(corrected.TokenOrigins, 1)
	s.True(bytes.Equal(corrected.TokenOrigins[0].DelegatorAddress, silent.Bytes()))

	liveRows := s.stakeRows(ctx, live.Bytes())
	s.Len(liveRows, 1)
	s.Equal(uint64(10), liveRows[0].block)
	s.Equal(own.Total, liveRows[0].amounts.Total)

	stillCopied, err := rk.GetReporterTokensAtBlock(ctx, silent.Bytes(), 10)
	s.NoError(err)
	s.Equal(math.NewInt(101), stillCopied)
	atUpgrade, err := rk.GetReporterTokensAtBlock(ctx, silent.Bytes(), uint64(stakeCopyUpgradeHeight))
	s.NoError(err)
	s.Equal(math.NewInt(1), atUpgrade)
	livePower, err := rk.GetReporterTokensAtBlock(ctx, live.Bytes(), uint64(stakeCopyUpgradeHeight))
	s.NoError(err)
	s.Equal(math.NewInt(1), livePower)

	silentFlagged, err := rk.StakeRecalcFlag.Has(ctx, silent.Bytes())
	s.NoError(err)
	s.True(silentFlagged, "corrected silent reporter must be flagged so the next report walks live stake")
	liveFlagged, err := rk.StakeRecalcFlag.Has(ctx, live.Bytes())
	s.NoError(err)
	s.False(liveFlagged, "uncorrected live reporter must not be flagged by the upgrade")

	beforeSecond := s.snapshotCount(ctx)
	_, err = handler(ctx, upgradetypes.Plan{Name: v621.UpgradeName}, updated)
	s.NoError(err)
	s.Equal(beforeSecond, s.snapshotCount(ctx))
}

type stakeRow struct {
	block   uint64
	version uint64
	amounts reportertypes.DelegationsAmounts
}

func (s *IntegrationTestSuite) stakeRows(ctx sdk.Context, reporter []byte) []stakeRow {
	var rows []stakeRow
	err := s.Setup.Reporterkeeper.StakeSnapshots.Walk(ctx, nil, func(key collections.Triple[[]byte, uint64, uint64], value reportertypes.DelegationsAmounts) (bool, error) {
		if bytes.Equal(key.K1(), reporter) {
			rows = append(rows, stakeRow{block: key.K2(), version: key.K3(), amounts: value})
		}
		return false, nil
	})
	s.NoError(err)
	return rows
}

func (s *IntegrationTestSuite) snapshotCount(ctx sdk.Context) int {
	n := 0
	err := s.Setup.Reporterkeeper.StakeSnapshots.Walk(ctx, nil, func(_ collections.Triple[[]byte, uint64, uint64], _ reportertypes.DelegationsAmounts) (bool, error) {
		n++
		return false, nil
	})
	s.NoError(err)
	return n
}
