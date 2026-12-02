// This file checks that a dispute can still collect stake that was moved to an
// unbonded validator after the report.
package integration_test

import (
	"encoding/hex"
	"time"

	"github.com/tellor-io/layer/testutil"
	"github.com/tellor-io/layer/testutil/sample"
	"github.com/tellor-io/layer/utils"
	disputekeeper "github.com/tellor-io/layer/x/dispute/keeper"
	disputetypes "github.com/tellor-io/layer/x/dispute/types"
	oracletypes "github.com/tellor-io/layer/x/oracle/types"
	reportertypes "github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

// createUnbondedValidator makes a validator too small to ever join the active set.
func (s *IntegrationTestSuite) createUnbondedValidator() sdk.ValAddress {
	s.T().Helper()
	ctx := s.Setup.Ctx
	privKeys := CreateRandomPrivateKeys(1)
	addr := s.Setup.ConvertToAccAddress(privKeys)[0]
	valAddr := sdk.ValAddress(addr)
	dust := sdk.NewInt64Coin(s.Setup.Denom, 1_000)
	s.Setup.MintTokens(addr, dust.Amount)

	valMsg, err := stakingtypes.NewMsgCreateValidator(
		valAddr.String(),
		privKeys[0].PubKey(),
		dust,
		stakingtypes.Description{Moniker: "dust"},
		stakingtypes.CommissionRates{
			Rate:          math.LegacyNewDecWithPrec(5, 1),
			MaxRate:       math.LegacyNewDecWithPrec(5, 1),
			MaxChangeRate: math.LegacyNewDec(0),
		},
		math.OneInt())
	s.NoError(err)
	_, err = stakingkeeper.NewMsgServerImpl(s.Setup.Stakingkeeper).CreateValidator(ctx, valMsg)
	s.NoError(err)

	// the end of the block is where validators become active; this one must not
	_, err = s.Setup.Stakingkeeper.EndBlocker(ctx)
	s.NoError(err)
	val, err := s.Setup.Stakingkeeper.GetValidator(ctx, valAddr)
	s.NoError(err)
	s.True(val.IsUnbonded())
	return valAddr
}

// poolBalance returns how many tokens a staking pool holds.
func (s *IntegrationTestSuite) poolBalance(pool string) math.Int {
	addr := s.Setup.Accountkeeper.GetModuleAddress(pool)
	return s.Setup.Bankkeeper.GetBalance(s.Setup.Ctx, addr, s.Setup.Denom).Amount
}

// Stake moved to an unbonded validator is collected, then returned to the same place.
func (s *IntegrationTestSuite) TestEscrowReporterStakeCollectsFromUnbondedValidator() {
	s.Setup.Ctx = s.Setup.Ctx.WithBlockHeight(1)
	ctx := s.Setup.Ctx
	stakingMsgServer := stakingkeeper.NewMsgServerImpl(s.Setup.Stakingkeeper)
	_, valAddrs, _ := s.createValidatorAccs([]uint64{100, 100})
	val1, val2 := valAddrs[0], valAddrs[1]
	unbondedVal := s.createUnbondedValidator()

	// the selector stakes a large amount on one validator and a small amount on another
	selector := sample.AccAddressBytes()
	large := math.NewInt(2_000_000)
	small := math.NewInt(10_000)
	s.Setup.MintTokens(selector, large.Add(small))
	_, err := stakingMsgServer.Delegate(ctx, stakingtypes.NewMsgDelegate(selector.String(), val1.String(), sdk.NewCoin(s.Setup.Denom, large)))
	s.NoError(err)
	_, err = stakingMsgServer.Delegate(ctx, stakingtypes.NewMsgDelegate(selector.String(), val2.String(), sdk.NewCoin(s.Setup.Denom, small)))
	s.NoError(err)

	// the stake record saved with the report lists both
	reportHeight := uint64(ctx.BlockHeight())
	hashId := []byte("unbonded-destination")
	s.NoError(s.Setup.Reporterkeeper.Report.Set(ctx, collections.Join([]byte{}, collections.Join(selector.Bytes(), reportHeight)), reportertypes.DelegationsAmounts{
		TokenOrigins: []*reportertypes.TokenOriginInfo{
			{DelegatorAddress: selector.Bytes(), ValidatorAddress: val1, Amount: large},
			{DelegatorAddress: selector.Bytes(), ValidatorAddress: val2, Amount: small},
		},
		Total: large.Add(small),
	}))

	// after the report, the small amount is moved to the unbonded validator
	_, err = stakingMsgServer.BeginRedelegate(ctx, stakingtypes.NewMsgBeginRedelegate(selector.String(), val2.String(), unbondedVal.String(), sdk.NewCoin(s.Setup.Denom, small)))
	s.NoError(err)

	disputeModule := s.Setup.Accountkeeper.GetModuleAddress(disputetypes.ModuleName)
	disputeBefore := s.Setup.Bankkeeper.GetBalance(ctx, disputeModule, s.Setup.Denom).Amount
	bondedBefore := s.poolBalance(stakingtypes.BondedPoolName)
	notBondedBefore := s.poolBalance(stakingtypes.NotBondedPoolName)

	// collecting the slash must not fail because of where the small amount now sits
	owed := math.NewInt(20_000)
	s.NoError(s.Setup.Reporterkeeper.EscrowReporterStake(ctx, selector, 2, reportHeight, owed, reportertypes.StakeSnapshotRef{}, hashId))

	received := s.Setup.Bankkeeper.GetBalance(ctx, disputeModule, s.Setup.Denom).Amount.Sub(disputeBefore)
	s.Equal(owed, received)
	stored, err := s.Setup.Reporterkeeper.DisputedDelegationAmounts.Get(ctx, hashId)
	s.NoError(err)
	s.Equal(owed, stored.Total)

	// part of it came from the unbonded validator, out of the not bonded pool
	fromUnbonded := math.ZeroInt()
	for _, origin := range stored.TokenOrigins {
		if sdk.ValAddress(origin.ValidatorAddress).Equals(unbondedVal) {
			fromUnbonded = fromUnbonded.Add(origin.Amount)
		}
	}
	s.True(fromUnbonded.IsPositive())
	s.Equal(fromUnbonded, notBondedBefore.Sub(s.poolBalance(stakingtypes.NotBondedPoolName)))
	s.Equal(owed.Sub(fromUnbonded), bondedBefore.Sub(s.poolBalance(stakingtypes.BondedPoolName)))

	// when the reporter wins, the stake goes back and the small amount is whole again
	s.NoError(s.Setup.Disputekeeper.ReturnSlashedTokens(ctx, disputetypes.Dispute{HashId: hashId}, math.ZeroInt()))
	del, err := s.Setup.Stakingkeeper.GetDelegation(ctx, selector, unbondedVal)
	s.NoError(err)
	val, err := s.Setup.Stakingkeeper.GetValidator(ctx, unbondedVal)
	s.NoError(err)
	s.Equal(small, val.TokensFromShares(del.Shares).TruncateInt())
	s.Equal(notBondedBefore, s.poolBalance(stakingtypes.NotBondedPoolName))
}

// Taking the last stake on an unbonded validator removes that validator, and the stake can still be returned.
func (s *IntegrationTestSuite) TestEscrowReporterStakeTakesLastStakeOnUnbondedValidator() {
	s.Setup.Ctx = s.Setup.Ctx.WithBlockHeight(1)
	ctx := s.Setup.Ctx
	stakingMsgServer := stakingkeeper.NewMsgServerImpl(s.Setup.Stakingkeeper)
	_, valAddrs, _ := s.createValidatorAccs([]uint64{100, 100})
	val1, val2 := valAddrs[0], valAddrs[1]
	unbondedVal := s.createUnbondedValidator()

	selector := sample.AccAddressBytes()
	large := math.NewInt(2_000_000)
	small := math.NewInt(10_000)
	s.Setup.MintTokens(selector, large.Add(small))
	_, err := stakingMsgServer.Delegate(ctx, stakingtypes.NewMsgDelegate(selector.String(), val1.String(), sdk.NewCoin(s.Setup.Denom, large)))
	s.NoError(err)
	_, err = stakingMsgServer.Delegate(ctx, stakingtypes.NewMsgDelegate(selector.String(), val2.String(), sdk.NewCoin(s.Setup.Denom, small)))
	s.NoError(err)

	reportHeight := uint64(ctx.BlockHeight())
	hashId := []byte("last-stake-on-unbonded")
	s.NoError(s.Setup.Reporterkeeper.Report.Set(ctx, collections.Join([]byte{}, collections.Join(selector.Bytes(), reportHeight)), reportertypes.DelegationsAmounts{
		TokenOrigins: []*reportertypes.TokenOriginInfo{
			{DelegatorAddress: selector.Bytes(), ValidatorAddress: val1, Amount: large},
			{DelegatorAddress: selector.Bytes(), ValidatorAddress: val2, Amount: small},
		},
		Total: large.Add(small),
	}))

	// the small amount moves to the unbonded validator, then the validator's owner pulls their own stake
	_, err = stakingMsgServer.BeginRedelegate(ctx, stakingtypes.NewMsgBeginRedelegate(selector.String(), val2.String(), unbondedVal.String(), sdk.NewCoin(s.Setup.Denom, small)))
	s.NoError(err)
	owner := sdk.AccAddress(unbondedVal)
	_, err = stakingMsgServer.Undelegate(ctx, stakingtypes.NewMsgUndelegate(owner.String(), unbondedVal.String(), sdk.NewInt64Coin(s.Setup.Denom, 1_000)))
	s.NoError(err)

	// a full slash takes everything, including all that is left on the unbonded validator
	owed := large.Add(small)
	disputeModule := s.Setup.Accountkeeper.GetModuleAddress(disputetypes.ModuleName)
	disputeBefore := s.Setup.Bankkeeper.GetBalance(ctx, disputeModule, s.Setup.Denom).Amount
	s.NoError(s.Setup.Reporterkeeper.EscrowReporterStake(ctx, selector, 2, reportHeight, owed, reportertypes.StakeSnapshotRef{}, hashId))
	s.Equal(owed, s.Setup.Bankkeeper.GetBalance(ctx, disputeModule, s.Setup.Denom).Amount.Sub(disputeBefore))
	_, err = s.Setup.Stakingkeeper.GetValidator(ctx, unbondedVal)
	s.ErrorIs(err, stakingtypes.ErrNoValidatorFound)

	// when the reporter wins, all of it comes back even though that validator is gone
	s.NoError(s.Setup.Disputekeeper.ReturnSlashedTokens(ctx, disputetypes.Dispute{HashId: hashId}, math.ZeroInt()))
	bonded, err := s.Setup.Stakingkeeper.GetDelegatorBonded(ctx, selector)
	s.NoError(err)
	unbonding, err := s.Setup.Stakingkeeper.GetDelegatorUnbonding(ctx, selector)
	s.NoError(err)
	s.Equal(owed, bonded.Add(unbonding))
	s.Equal(disputeBefore, s.Setup.Bankkeeper.GetBalance(ctx, disputeModule, s.Setup.Denom).Amount)
}

// A dispute still opens, slashes and jails when the reporter moved stake to an unbonded validator.
func (s *IntegrationTestSuite) TestProposeDisputeWhenStakeMovedToUnbondedValidator() {
	s.Setup.Ctx = s.Setup.Ctx.WithBlockTime(time.Now()).WithBlockHeight(10)
	ctx := s.Setup.Ctx
	stakingMsgServer := stakingkeeper.NewMsgServerImpl(s.Setup.Stakingkeeper)
	valAccs, valAddrs, _ := s.createValidatorAccs([]uint64{100, 200})
	reporter := valAccs[0]
	otherVal := valAddrs[1]
	unbondedVal := s.createUnbondedValidator()

	// besides their main stake, the reporter keeps a small amount on another validator
	small := math.NewInt(10_000)
	s.Setup.MintTokens(reporter, small)
	_, err := stakingMsgServer.Delegate(ctx, stakingtypes.NewMsgDelegate(reporter.String(), otherVal.String(), sdk.NewCoin(s.Setup.Denom, small)))
	s.NoError(err)
	s.NoError(s.Setup.Reporterkeeper.Reporters.Set(ctx, reporter, reportertypes.NewReporter(reportertypes.DefaultMinCommissionRate, math.OneInt(), "reporter_moniker")))
	s.NoError(s.Setup.Reporterkeeper.Selectors.Set(ctx, reporter, reportertypes.NewSelection(reporter, 1)))

	// the reporter reports, which saves a record of their stake
	queryId := utils.QueryIDFromData(btcQueryData)
	stake, err := s.Setup.Reporterkeeper.ReporterStake(ctx, reporter, queryId)
	s.NoError(err)
	report := oracletypes.MicroReport{
		Reporter:        reporter.String(),
		Power:           uint64(sdk.TokensToConsensusPower(stake, sdk.DefaultPowerReduction)),
		QueryId:         queryId,
		QueryType:       "SpotPrice",
		AggregateMethod: "weighted-median",
		Value:           testutil.EncodeValue(1.00),
		Timestamp:       ctx.BlockTime(),
		Cyclelist:       true,
		BlockNumber:     uint64(ctx.BlockHeight()),
		MetaId:          1,
	}
	s.NoError(s.Setup.Oraclekeeper.Reports.Set(ctx, collections.Join3(report.QueryId, reporter.Bytes(), report.MetaId), report))

	// after the report, the small amount is moved to the unbonded validator
	_, err = stakingMsgServer.BeginRedelegate(ctx, stakingtypes.NewMsgBeginRedelegate(reporter.String(), otherVal.String(), unbondedVal.String(), sdk.NewCoin(s.Setup.Denom, small)))
	s.NoError(err)

	// a fully paid dispute must still go through
	disputer := s.newKeysWithTokens()
	s.Setup.MintTokens(disputer, math.NewInt(100_000_000))
	fee, err := s.Setup.Disputekeeper.GetDisputeFee(ctx, report, disputetypes.Warning)
	s.NoError(err)
	_, err = disputekeeper.NewMsgServerImpl(s.Setup.Disputekeeper).ProposeDispute(ctx, &disputetypes.MsgProposeDispute{
		Creator:          disputer.String(),
		DisputedReporter: report.Reporter,
		ReportMetaId:     report.MetaId,
		ReportQueryId:    hex.EncodeToString(report.QueryId),
		Fee:              sdk.NewCoin(s.Setup.Denom, fee),
		DisputeCategory:  disputetypes.Warning,
	})
	s.NoError(err)

	dispute, err := s.Setup.Disputekeeper.GetDisputeByReporter(ctx, report, disputetypes.Warning)
	s.NoError(err)
	s.Equal(disputetypes.Voting, dispute.DisputeStatus)
	jailed, err := s.Setup.Reporterkeeper.Reporters.Get(ctx, reporter)
	s.NoError(err)
	s.True(jailed.Jailed)

	// the slash was collected in full, some of it from the unbonded validator
	escrowed, err := s.Setup.Reporterkeeper.DisputedDelegationAmounts.Get(ctx, dispute.HashId)
	s.NoError(err)
	s.Equal(dispute.SlashAmount, escrowed.Total)
	fromUnbonded := math.ZeroInt()
	for _, origin := range escrowed.TokenOrigins {
		if sdk.ValAddress(origin.ValidatorAddress).Equals(unbondedVal) {
			fromUnbonded = fromUnbonded.Add(origin.Amount)
		}
	}
	s.True(fromUnbonded.IsPositive())
}
