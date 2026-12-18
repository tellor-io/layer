package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"

	interchaintest "github.com/strangelove-ventures/interchaintest/v8"
	"github.com/strangelove-ventures/interchaintest/v8/chain/cosmos"
	"github.com/strangelove-ventures/interchaintest/v8/testutil"
	"github.com/stretchr/testify/require"
	"github.com/tellor-io/layer/e2e"
	layerutil "github.com/tellor-io/layer/testutil"
	layertypes "github.com/tellor-io/layer/types"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// SpotPrice queries shared with dispute_test.go. A reporter must not submit the
// same query twice inside one report window, so callers rotate through these.
var stakeCopyQueries = []string{
	bnbQData, xrpQData, solQData, dotQData, trxQData,
	suiQData, bchQData, ltcQData, dogeQData, hypeQData,
}

const stakeCopyPowerCap = "a shortfall means a power cap clipped the snapshot"

type stakeCopyEnv struct {
	chain        *cosmos.CosmosChain
	ctx          context.Context
	val0         e2e.ValidatorInfo
	val1         e2e.ValidatorInfo
	tip          sdk.Coin
	queryN       int
	disputerN    int
	val0Disputed bool
}

type stakeCopyShell struct {
	addr string
	info e2e.ValidatorInfo
	bond math.Int
}

func newStakeCopyEnv(t *testing.T) (*stakeCopyEnv, *interchaintest.Interchain) {
	t.Helper()
	require := require.New(t)

	chain, ic, ctx := e2e.SetupChain(t, 2, 0)
	validators, err := e2e.GetValidators(ctx, chain)
	require.NoError(err)
	require.GreaterOrEqual(len(validators), 2)
	val0, val1 := validators[0], validators[1]

	require.NoError(e2e.TurnOnMinting(ctx, chain, val0.Node))
	require.NoError(testutil.WaitForBlocks(ctx, 7, val0.Node))
	for i, val := range []e2e.ValidatorInfo{val0, val1} {
		_, err := val.Node.ExecTx(ctx, val.AccAddr, "reporter", "create-reporter", commissRate, "1000000",
			fmt.Sprintf("stake_copy_val_%d", i), "--keyring-dir", val.Node.HomeDir())
		require.NoError(err)
	}
	require.NoError(testutil.WaitForBlocks(ctx, 2, val0.Node))

	return &stakeCopyEnv{
		chain: chain,
		ctx:   ctx,
		val0:  val0,
		val1:  val1,
		tip:   sdk.NewCoin("loya", math.NewInt(1*1e6)),
	}, ic
}

func (e *stakeCopyEnv) user(addr string) e2e.ValidatorInfo {
	return e2e.ValidatorInfo{Node: e.val0.Node, AccAddr: addr}
}

func (e *stakeCopyEnv) nextQuery() string {
	q := stakeCopyQueries[e.queryN%len(stakeCopyQueries)]
	e.queryN++
	return q
}

func (e *stakeCopyEnv) fundShell(t *testing.T, name string) stakeCopyShell {
	t.Helper()
	require := require.New(t)

	user := interchaintest.GetAndFundTestUsers(t, e.ctx, name, math.NewInt(5_000*1e6), e.chain)[0]
	addr := user.FormattedAddress()
	_, err := e.val0.Node.ExecTx(e.ctx, addr, "staking", "delegate", e.val0.ValAddr,
		sdk.NewCoin("loya", math.NewInt(1_000_000)).String(),
		"--keyring-dir", e.val0.Node.HomeDir(), "--fees", "10loya")
	require.NoError(err)
	_, err = e.val0.Node.ExecTx(e.ctx, addr, "reporter", "create-reporter", commissRate, "1000000", name,
		"--keyring-dir", e.val0.Node.HomeDir(), "--fees", "5loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(e.ctx, 2, e.val0.Node))

	bond, err := queryDelegationAmount(e.ctx, e.chain, addr, e.val0.ValAddr)
	require.NoError(err)
	return stakeCopyShell{addr: addr, info: e.user(addr), bond: bond}
}

// fundSelector bonds the selector to both validators and selects reporter.
// Two origins are intentional: a copied vote has to move every origin.
func (e *stakeCopyEnv) fundSelector(t *testing.T, name, reporter string) string {
	t.Helper()
	require := require.New(t)

	user := interchaintest.GetAndFundTestUsers(t, e.ctx, name, math.NewInt(5_000*1e6), e.chain)[0]
	addr := user.FormattedAddress()
	del := sdk.NewCoin("loya", math.NewInt(1_000*1e6))
	for _, val := range []e2e.ValidatorInfo{e.val0, e.val1} {
		_, err := e.val0.Node.ExecTx(e.ctx, addr, "staking", "delegate", val.ValAddr, del.String(),
			"--keyring-dir", e.val0.Node.HomeDir(), "--fees", "10loya")
		require.NoError(err)
	}
	require.NoError(testutil.WaitForBlocks(e.ctx, 2, e.val0.Node))
	_, err := e.val0.Node.ExecTx(e.ctx, addr, "reporter", "select-reporter", reporter,
		"--keyring-dir", e.val0.Node.HomeDir(), "--fees", "5loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(e.ctx, 2, e.val0.Node))
	require.Equal(reporter, e.selectorReporter(t, addr))
	return addr
}

func (e *stakeCopyEnv) bothDelegations(t *testing.T, delegator string) math.Int {
	t.Helper()
	require := require.New(t)
	total := math.ZeroInt()
	for _, val := range []e2e.ValidatorInfo{e.val0, e.val1} {
		amt, err := queryDelegationAmount(e.ctx, e.chain, delegator, val.ValAddr)
		require.NoError(err)
		total = total.Add(amt)
	}
	return total
}

func (e *stakeCopyEnv) selectorReporter(t *testing.T, selector string) string {
	t.Helper()
	require := require.New(t)
	res, _, err := e2e.QueryWithTimeout(e.ctx, e.val0.Node, "reporter", "selector-reporter", selector)
	require.NoError(err)
	var got e2e.QuerySelectorReporterResponse
	require.NoError(json.Unmarshal(res, &got))
	return got.Reporter
}

func (e *stakeCopyEnv) submit(t *testing.T, reporter e2e.ValidatorInfo) e2e.MicroReport {
	t.Helper()
	require := require.New(t)
	qData := e.nextQuery()
	if reporter.AccAddr == e.val0.AccAddr {
		submitSpotPriceReport(t, e.ctx, reporter, qData, e.tip)
		return latestReporterReport(t, e.ctx, e.val0.Node, reporter.AccAddr)
	}
	// voter_power adds the voter's tips. Fund the query from val0 so a measured
	// shell or selector vote is reporter stake only.
	require.NoError(testutil.WaitForBlocks(e.ctx, 1, e.val0.Node))
	_, _, err := e.val0.Node.Exec(e.ctx,
		e.val0.Node.TxCommand(e.val0.AccAddr, "oracle", "tip", qData, e.tip.String(),
			"--fees", "25loya", "--keyring-dir", e.val0.Node.HomeDir()),
		e.val0.Node.Chain.Config().Env,
	)
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(e.ctx, 1, e.val0.Node))
	_, err = reporter.Node.ExecTx(e.ctx, reporter.AccAddr, "oracle", "submit-value", qData, layerutil.EncodeValue(50000.99),
		"--keyring-dir", reporter.Node.HomeDir(), "--gas", "500000", "--fees", "25loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(e.ctx, 2, reporter.Node))
	return latestReporterReport(t, e.ctx, e.val0.Node, reporter.AccAddr)
}

// scheduleSwitch stores a pending handoff. Selection stays on outgoing until a
// later report from the destination applies it.
func (e *stakeCopyEnv) scheduleSwitch(t *testing.T, selector, dest, outgoing string) {
	t.Helper()
	require := require.New(t)
	_, err := e.val0.Node.ExecTx(e.ctx, selector, "reporter", "switch-reporter", dest,
		"--keyring-dir", e.val0.Node.HomeDir(), "--fees", "5loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(e.ctx, 2, e.val0.Node))
	require.Equal(outgoing, e.selectorReporter(t, selector), "switch stays pending on the outgoing reporter")
}

// finalizeSwitch submits from the destination. SpotPrice locks a switch until
// two blocks after the outgoing report, so a first submit that is still inside
// that window is retried on a new query.
func (e *stakeCopyEnv) finalizeSwitch(t *testing.T, reporter e2e.ValidatorInfo, selector, dest string) e2e.MicroReport {
	t.Helper()
	require := require.New(t)
	e.submit(t, reporter)
	if e.selectorReporter(t, selector) != dest {
		require.NoError(testutil.WaitForBlocks(e.ctx, 3, e.val0.Node))
		e.submit(t, reporter)
	}
	require.Equal(dest, e.selectorReporter(t, selector), "destination report must finalize the pending switch")
	return latestReporterReport(t, e.ctx, e.val0.Node, reporter.AccAddr)
}

func (e *stakeCopyEnv) disputeIDs(t *testing.T) map[string]struct{} {
	t.Helper()
	require := require.New(t)
	ids := map[string]struct{}{}
	res, _, err := e2e.QueryWithTimeout(e.ctx, e.val0.Node, "dispute", "disputes")
	require.NoError(err)
	var disputes e2e.Disputes2
	require.NoError(json.Unmarshal(res, &disputes))
	for _, d := range disputes.Disputes {
		if d.DisputeID != "" {
			ids[d.DisputeID] = struct{}{}
		}
	}
	return ids
}

// openWarning disputes a fresh val0 SpotPrice report.
// A second warning on a report that is still voting is rejected, so each
// measured height needs its own validator report. A warning dispute jails that
// reporter with a zero duration; the next report unjails first, because a
// jailed reporter cannot submit.
func (e *stakeCopyEnv) openWarning(t *testing.T) string {
	t.Helper()
	require := require.New(t)
	if e.val0Disputed {
		_, err := e.val0.Node.ExecTx(e.ctx, e.val0.AccAddr, "reporter", "unjail-reporter", e.val0.AccAddr,
			"--keyring-dir", e.val0.Node.HomeDir(), "--gas", "500000", "--fees", "50loya")
		require.NoError(err)
		require.NoError(testutil.WaitForBlocks(e.ctx, 2, e.val0.Node))
	}
	report := e.submit(t, e.val0)
	e.disputerN++
	key := fmt.Sprintf("stake_copy_disp_%d", e.disputerN)
	before := e.disputeIDs(t)

	power, err := strconv.ParseUint(report.Power, 10, 64)
	require.NoError(err)
	fee := warningDisputeFeeFromReportPower(power)
	fund := fee.Add(math.NewInt(100_000 * 1e6))
	disputer := interchaintest.GetAndFundTestUsers(t, e.ctx, key, fund, e.chain)[0]
	_, err = e.val0.Node.ExecTx(e.ctx, disputer.FormattedAddress(), "dispute", "propose-dispute",
		report.Reporter, report.MetaId, report.QueryID,
		warning, sdk.NewCoin("loya", fee).String(), notFromBond,
		"--keyring-dir", e.val0.Node.HomeDir(), "--gas", peelRevoteVoteGas, "--fees", peelRevoteVoteFees,
	)
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(e.ctx, 2, e.val0.Node))

	after := e.disputeIDs(t)
	var id string
	n := 0
	for candidate := range after {
		if _, seen := before[candidate]; !seen {
			id = candidate
			n++
		}
	}
	require.Equalf(1, n, "propose-dispute should add one dispute, before %v after %v", before, after)
	requireDisputeVoting(t, e.ctx, e.val0.Node, id)
	e.val0Disputed = true
	return id
}

// tipSelectorFunds tips before a dispute is opened. Vote power reads tips at
// the dispute height, so a tip after the dispute does not let a zero-power
// selector vote.
func (e *stakeCopyEnv) tipSelectorFunds(t *testing.T, selector string) {
	t.Helper()
	tipSelector(t, e.ctx, e.val0, selector, bnbQData, e.tip)
}

func (e *stakeCopyEnv) voteSupport(t *testing.T, voter, disputeID string) uint64 {
	t.Helper()
	require := require.New(t)
	txHash, err := execDisputeVoteTx(e.ctx, e.val0.Node, voter, disputeID, "vote-support")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(e.ctx, 2, e.val0.Node))
	return voteTxReporterPower(t, e.ctx, e.val0.Node, txHash)
}

func (e *stakeCopyEnv) unbond(t *testing.T, delegator, validator string, amt math.Int) {
	t.Helper()
	require := require.New(t)
	_, err := e.val0.Node.ExecTx(e.ctx, delegator, "staking", "unbond", validator, amt.String()+"loya",
		"--keyring-dir", e.val0.Node.HomeDir(), "--gas", "500000", "--fees", "50loya")
	require.NoError(err)
}

func (e *stakeCopyEnv) unbondBoth(t *testing.T, delegator string) {
	t.Helper()
	require := require.New(t)
	for _, val := range []e2e.ValidatorInfo{e.val0, e.val1} {
		amt, err := queryDelegationAmount(e.ctx, e.chain, delegator, val.ValAddr)
		require.NoError(err)
		e.unbond(t, delegator, val.ValAddr, amt)
	}
	require.NoError(testutil.WaitForBlocks(e.ctx, 2, e.val0.Node))
}

func nearTokenSlack(want uint64) uint64 {
	slack := layertypes.PowerReduction.Uint64()
	if want/100 > slack {
		slack = want / 100
	}
	return slack
}

func requireReportIncludes(t *testing.T, report e2e.MicroReport, tokens math.Int, what string) {
	t.Helper()
	power, err := strconv.ParseUint(report.Power, 10, 64)
	require.NoError(t, err)
	requireNearTokens(t, reportTokenFloor(power), tokens.Uint64(), what)
}

func requireIncludesSelector(t *testing.T, got uint64, bond, selectorStake math.Int, what string) {
	t.Helper()
	requireNearTokens(t, got, bond.Add(selectorStake).Uint64(), what+"; "+stakeCopyPowerCap)
}

func requireOwnBondOnly(t *testing.T, got uint64, bond, selectorStake math.Int, what string) {
	t.Helper()
	requireNearTokens(t, got, bond.Uint64(), what+" is the shell bond only")
	require.Greaterf(t, got, bond.Uint64()/2, "%s should include the shell bond", what)
	require.Lessf(t, got, selectorStake.Uint64(), "%s must not include selector stake", what)
}

// requireLessByMoreThanSlack fails when got could also pass requireNearTokens against full.
func requireLessByMoreThanSlack(t *testing.T, got, full uint64, what string) {
	t.Helper()
	slack := nearTokenSlack(full)
	require.Greaterf(t, full, got, "%s: vote %d is not below %d", what, got, full)
	require.Greaterf(t, full-got, slack, "%s: vote %d is only %d below %d; slack is %d", what, got, full-got, full, slack)
}

func requireSelectorExcludedFromTally(t *testing.T, ctx context.Context, node *cosmos.ChainNode, selector, disputeID string) {
	t.Helper()
	require := require.New(t)
	before, err := fetchReporterTally(ctx, node, disputeID)
	require.NoError(err)
	userBefore, err := fetchUserTallyPowerVoted(ctx, node, disputeID)
	require.NoError(err)

	_, err = execDisputeVoteTx(ctx, node, selector, disputeID, "vote-support")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, node))

	after, err := fetchReporterTally(ctx, node, disputeID)
	require.NoError(err)
	require.Equal(before.totalPowerVoted, after.totalPowerVoted, "selector with no reporter-group power must not increase the reporter tally")
	userAfter, err := fetchUserTallyPowerVoted(ctx, node, disputeID)
	require.NoError(err)
	require.Greater(userAfter, userBefore, "selector tip must increase user tally power")
}

// TestMultiHopSelectorVoteCopyE2E is the copied-vote bug. Scheduling a switch
// removes the selector from the outgoing snapshot immediately, so silent
// reporters cannot each vote the selector's full stake.
func TestMultiHopSelectorVoteCopyE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping multi-hop selector vote copy e2e in short mode")
	}
	require := require.New(t)
	cosmos.SetSDKConfig("tellor")
	env, ic := newStakeCopyEnv(t)
	defer ic.Close()

	r1 := env.fundShell(t, "hop_r1")
	r2 := env.fundShell(t, "hop_r2")
	r3 := env.fundShell(t, "hop_r3")
	// A shell with no snapshot has zero vote power. These reports store each
	// shell's own bond before the selector arrives.
	env.submit(t, r1.info)
	env.submit(t, r2.info)
	env.submit(t, r3.info)

	selector := env.fundSelector(t, "hop_selector", r1.addr)
	inclusive := env.submit(t, r1.info)
	selectorStake := env.bothDelegations(t, selector)
	require.True(selectorStake.GT(r1.bond.MulRaw(10)), "selector stake must dwarf a shell bond")
	requireReportIncludes(t, inclusive, r1.bond.Add(selectorStake),
		"R1 report includes the selector; "+stakeCopyPowerCap)

	d0 := env.openWarning(t)
	d0R1 := env.voteSupport(t, r1.addr, d0)
	requireIncludesSelector(t, d0R1, r1.bond, selectorStake, "D0 R1 vote")
	requireDisputeVoting(t, env.ctx, env.val0.Node, d0)

	env.scheduleSwitch(t, selector, r2.addr, r1.addr)
	env.tipSelectorFunds(t, selector)
	d1 := env.openWarning(t)
	d1R1 := env.voteSupport(t, r1.addr, d1)
	requireOwnBondOnly(t, d1R1, r1.bond, selectorStake, "D1 R1 vote")
	d1R2 := env.voteSupport(t, r2.addr, d1)
	requireOwnBondOnly(t, d1R2, r2.bond, selectorStake, "D1 R2 vote")
	requireSelectorExcludedFromTally(t, env.ctx, env.val0.Node, selector, d1)
	requireDisputeVoting(t, env.ctx, env.val0.Node, d1)

	r2Report := env.finalizeSwitch(t, r2.info, selector, r2.addr)
	requireReportIncludes(t, r2Report, r2.bond.Add(selectorStake), "R2 report includes the selector")

	env.scheduleSwitch(t, selector, r3.addr, r2.addr)
	env.tipSelectorFunds(t, selector)
	d2 := env.openWarning(t)
	d2R1 := env.voteSupport(t, r1.addr, d2)
	d2R2 := env.voteSupport(t, r2.addr, d2)
	d2R3 := env.voteSupport(t, r3.addr, d2)
	requireOwnBondOnly(t, d2R1, r1.bond, selectorStake, "D2 R1 vote")
	requireOwnBondOnly(t, d2R2, r2.bond, selectorStake, "D2 R2 vote")
	requireOwnBondOnly(t, d2R3, r3.bond, selectorStake, "D2 R3 vote")

	tallyBefore, err := fetchReporterTally(env.ctx, env.val0.Node, d2)
	require.NoError(err)
	userBefore, err := fetchUserTallyPowerVoted(env.ctx, env.val0.Node, d2)
	require.NoError(err)
	env.voteSupport(t, selector, d2)
	tallyAfter, err := fetchReporterTally(env.ctx, env.val0.Node, d2)
	require.NoError(err)
	userAfter, err := fetchUserTallyPowerVoted(env.ctx, env.val0.Node, d2)
	require.NoError(err)
	require.GreaterOrEqual(tallyAfter.totalPowerVoted, tallyBefore.totalPowerVoted)
	increase := tallyAfter.totalPowerVoted - tallyBefore.totalPowerVoted
	require.Equal(uint64(0), increase, "pending selector must not add reporter power on D2")
	require.Greater(userAfter, userBefore, "selector tip must increase user tally power on D2")
	shellBonds := r1.bond.Add(r2.bond).Add(r3.bond)
	sum := d2R1 + d2R2 + d2R3 + increase
	requireNearTokens(t, sum, shellBonds.Uint64(), "D2 shell votes plus the selector's reporter-tally increase")
	require.Less(sum, selectorStake.Uint64(), "D2 must not contain two or three copies of the selector stake")
	requireDisputeVoting(t, env.ctx, env.val0.Node, d2)

	r3Report := env.finalizeSwitch(t, r3.info, selector, r3.addr)
	requireReportIncludes(t, r3Report, r3.bond.Add(selectorStake), "R3 report includes the selector")

	d3 := env.openWarning(t)
	d3R3 := env.voteSupport(t, r3.addr, d3)
	d3R1 := env.voteSupport(t, r1.addr, d3)
	d3R2 := env.voteSupport(t, r2.addr, d3)
	requireIncludesSelector(t, d3R3, r3.bond, selectorStake, "D3 R3 vote")
	requireOwnBondOnly(t, d3R1, r1.bond, selectorStake, "D3 R1 vote")
	requireOwnBondOnly(t, d3R2, r2.bond, selectorStake, "D3 R2 vote")
	requireDisputeVoting(t, env.ctx, env.val0.Node, d3)

	env.unbondBoth(t, selector)
	d4 := env.openWarning(t)
	d4R3 := env.voteSupport(t, r3.addr, d4)
	d4R1 := env.voteSupport(t, r1.addr, d4)
	d4R2 := env.voteSupport(t, r2.addr, d4)
	requireNearTokens(t, d4R3, d3R3, "D4 R3 keeps the snapshotted selector stake after unbonding")
	requireOwnBondOnly(t, d4R1, r1.bond, selectorStake, "D4 R1 vote")
	requireOwnBondOnly(t, d4R2, r2.bond, selectorStake, "D4 R2 vote")
	requireDisputeVoting(t, env.ctx, env.val0.Node, d4)
}

// TestPendingSwitchCancelRestoresVotePowerE2E drops a pending handoff by
// self-demoting the destination. The outgoing reporter gets the selector's
// current stake back in that transaction, even though it never reports again.
func TestPendingSwitchCancelRestoresVotePowerE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping pending-switch cancel e2e in short mode")
	}
	require := require.New(t)
	cosmos.SetSDKConfig("tellor")
	env, ic := newStakeCopyEnv(t)
	defer ic.Close()

	r1 := env.fundShell(t, "cancel_r1")
	r2 := env.fundShell(t, "cancel_r2")
	r3 := env.fundShell(t, "cancel_r3")
	selector := env.fundSelector(t, "cancel_selector", r1.addr)

	inclusive := env.submit(t, r1.info)
	selectorStake := env.bothDelegations(t, selector)
	require.True(selectorStake.GT(r1.bond.MulRaw(10)), "selector stake must dwarf a shell bond")
	requireReportIncludes(t, inclusive, r1.bond.Add(selectorStake),
		"R1 report includes the selector; "+stakeCopyPowerCap)

	env.scheduleSwitch(t, selector, r2.addr, r1.addr)
	val0Del, err := queryDelegationAmount(env.ctx, env.chain, selector, env.val0.ValAddr)
	require.NoError(err)
	half := val0Del.QuoRaw(2)
	require.True(half.IsPositive())
	env.unbond(t, selector, env.val0.ValAddr, half)
	require.NoError(testutil.WaitForBlocks(env.ctx, 2, env.val0.Node))
	selectorStakeAfter := env.bothDelegations(t, selector)
	require.True(selectorStakeAfter.IsPositive())
	require.True(selectorStakeAfter.LT(selectorStake))

	// R2 never reports, so its self-demotion is already past the unlock height.
	env.scheduleSwitch(t, r2.addr, r3.addr, r2.addr)
	env.finalizeSwitch(t, r3.info, r2.addr, r3.addr)
	require.Equal(r1.addr, env.selectorReporter(t, selector), "cancelled selector stays on R1")
	require.Equal(r3.addr, env.selectorReporter(t, r2.addr), "R2 self-demotion lands on R3")

	disputeID := env.openWarning(t)
	r1Vote := env.voteSupport(t, r1.addr, disputeID)
	requireNearTokens(t, r1Vote, r1.bond.Add(selectorStakeAfter).Uint64(),
		"R1 vote is restored to the post-undelegate selector stake")
	requireLessByMoreThanSlack(t, r1Vote, r1.bond.Add(selectorStake).Uint64(),
		"restored stake must be the post-undelegate amount")
	// R3's finalize report is the snapshot this dispute reads. R2's self-demotion
	// arrives in that same report, so the group can include both shell bonds.
	// The selector was cancelled back to R1.
	r3Vote := env.voteSupport(t, r3.addr, disputeID)
	requireNearTokens(t, r3Vote, r3.bond.Add(r2.bond).Uint64(),
		"R3 vote is shell stake after the self-demotion, not the selector")
	require.Less(r3Vote, selectorStake.Uint64(), "R3 must not receive the selector stake")
	requireDisputeVoting(t, env.ctx, env.val0.Node, disputeID)
}

// TestSwitchRetargetKeepsSelectorExcludedE2E replaces a pending destination.
// That does not snapshot again and does not put the selector back on the
// reporter they are leaving.
func TestSwitchRetargetKeepsSelectorExcludedE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping switch retarget e2e in short mode")
	}
	require := require.New(t)
	cosmos.SetSDKConfig("tellor")
	env, ic := newStakeCopyEnv(t)
	defer ic.Close()

	r1 := env.fundShell(t, "retarget_r1")
	r2 := env.fundShell(t, "retarget_r2")
	r3 := env.fundShell(t, "retarget_r3")
	env.submit(t, r1.info)
	env.submit(t, r2.info)
	env.submit(t, r3.info)

	selector := env.fundSelector(t, "retarget_selector", r1.addr)
	inclusive := env.submit(t, r1.info)
	selectorStake := env.bothDelegations(t, selector)
	require.True(selectorStake.GT(r1.bond.MulRaw(10)), "selector stake must dwarf a shell bond")
	requireReportIncludes(t, inclusive, r1.bond.Add(selectorStake),
		"R1 report includes the selector; "+stakeCopyPowerCap)
	setupPower, err := strconv.ParseUint(inclusive.Power, 10, 64)
	require.NoError(err)

	env.scheduleSwitch(t, selector, r2.addr, r1.addr)
	r1BondBefore, err := queryDelegationAmount(env.ctx, env.chain, r1.addr, env.val0.ValAddr)
	require.NoError(err)
	_, err = env.val0.Node.ExecTx(env.ctx, r1.addr, "staking", "delegate", env.val0.ValAddr,
		sdk.NewCoin("loya", math.NewInt(1_000_000)).String(),
		"--keyring-dir", env.val0.Node.HomeDir(), "--fees", "10loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(env.ctx, 2, env.val0.Node))
	r1BondAfter, err := queryDelegationAmount(env.ctx, env.chain, r1.addr, env.val0.ValAddr)
	require.NoError(err)
	require.True(r1BondAfter.GT(r1BondBefore))

	env.scheduleSwitch(t, selector, r3.addr, r1.addr)

	d1 := env.openWarning(t)
	d1R1 := env.voteSupport(t, r1.addr, d1)
	d1R2 := env.voteSupport(t, r2.addr, d1)
	d1R3 := env.voteSupport(t, r3.addr, d1)
	// requireNearTokens slack is one TRB, the same size as the extra bond, so
	// the ceiling is what rejects a retarget that snapshotted the new bond.
	requireOwnBondOnly(t, d1R1, r1BondBefore, selectorStake, "retarget dispute R1 vote")
	require.Less(d1R1, r1BondBefore.Add(math.NewInt(500_000)).Uint64(),
		"retarget must not snapshot the extra bond; the vote reads the schedule snapshot")
	requireOwnBondOnly(t, d1R2, r2.bond, selectorStake, "retarget dispute R2 vote")
	requireOwnBondOnly(t, d1R3, r3.bond, selectorStake, "retarget dispute R3 vote")
	requireDisputeVoting(t, env.ctx, env.val0.Node, d1)

	r3Report := env.finalizeSwitch(t, r3.info, selector, r3.addr)
	requireReportIncludes(t, r3Report, r3.bond.Add(selectorStake), "R3 report includes the selector")

	r1Again := env.submit(t, r1.info)
	newPower, err := strconv.ParseUint(r1Again.Power, 10, 64)
	require.NoError(err)
	queried, err := e2e.QueryReporterPower(env.ctx, env.val0.Node, r1.addr)
	require.NoError(err)
	require.Equal(newPower, queried, "R1 report power matches the reporter query")
	expectedPower := r1BondAfter.Quo(layertypes.PowerReduction).Uint64()
	require.InDeltaf(float64(expectedPower), float64(newPower), 2,
		"R1 power should be the extra bond without the selector, got %d want %d", newPower, expectedPower)
	drop := int64(setupPower) - int64(newPower)
	selectorPower := selectorStake.Quo(layertypes.PowerReduction).Int64()
	require.InDeltaf(float64(selectorPower), float64(drop), 5,
		"R1 power should fall by about the selector stake, drop %d want %d", drop, selectorPower)

	d2 := env.openWarning(t)
	d2R3 := env.voteSupport(t, r3.addr, d2)
	d2R1 := env.voteSupport(t, r1.addr, d2)
	d2R2 := env.voteSupport(t, r2.addr, d2)
	requireIncludesSelector(t, d2R3, r3.bond, selectorStake, "post-retarget R3 vote")
	requireNearTokens(t, d2R1, r1BondAfter.Uint64(), "post-retarget R1 vote is the extra bond")
	require.Greater(d2R1, r1BondBefore.Add(math.NewInt(500_000)).Uint64(),
		"R1's report must pick up the extra bond the retarget left flagged")
	require.Less(d2R1, selectorStake.Uint64(), "post-retarget R1 vote must not include the selector")
	requireOwnBondOnly(t, d2R2, r2.bond, selectorStake, "post-retarget R2 vote")
	requireDisputeVoting(t, env.ctx, env.val0.Node, d2)
}

// TestCreateReporterFromSelectorExcludesOldReporterE2E schedules the same
// departure when an existing selector creates their own reporter. The old
// reporter loses them immediately. The selector's report, after unlock, is
// the one that holds the stake.
func TestCreateReporterFromSelectorExcludesOldReporterE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping create-reporter departure e2e in short mode")
	}
	require := require.New(t)
	cosmos.SetSDKConfig("tellor")
	env, ic := newStakeCopyEnv(t)
	defer ic.Close()

	r1 := env.fundShell(t, "create_r1")
	selector := env.fundSelector(t, "create_selector", r1.addr)
	inclusive := env.submit(t, r1.info)
	selectorStake := env.bothDelegations(t, selector)
	require.True(selectorStake.GT(r1.bond.MulRaw(10)), "selector stake must dwarf a shell bond")
	requireReportIncludes(t, inclusive, r1.bond.Add(selectorStake),
		"R1 report includes the selector; "+stakeCopyPowerCap)

	_, err := env.val0.Node.ExecTx(env.ctx, selector, "reporter", "create-reporter", commissRate, "1000000", "selector_reporter",
		"--keyring-dir", env.val0.Node.HomeDir(), "--fees", "5loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(env.ctx, 2, env.val0.Node))
	require.Equal(r1.addr, env.selectorReporter(t, selector), "selection stays on R1 until the selector reports")

	res, _, err := e2e.QueryWithTimeout(env.ctx, env.val0.Node, "reporter", "reporter", selector)
	require.NoError(err)
	var created e2e.QueryReporterResponse
	require.NoError(json.Unmarshal(res, &created))
	require.NotNil(created.Reporter)
	require.NotNil(created.Reporter.Metadata)
	require.Equal(selector, created.Reporter.Address)
	require.Equal("selector_reporter", created.Reporter.Metadata.Moniker)

	env.tipSelectorFunds(t, selector)
	d1 := env.openWarning(t)
	d1R1 := env.voteSupport(t, r1.addr, d1)
	requireOwnBondOnly(t, d1R1, r1.bond, selectorStake, "create-reporter dispute R1 vote")
	requireSelectorExcludedFromTally(t, env.ctx, env.val0.Node, selector, d1)
	requireDisputeVoting(t, env.ctx, env.val0.Node, d1)

	own := env.user(selector)
	ownReport := env.finalizeSwitch(t, own, selector, selector)
	requireReportIncludes(t, ownReport, selectorStake, "selector report includes their stake")

	d2 := env.openWarning(t)
	selectorVote := env.voteSupport(t, selector, d2)
	r1Vote := env.voteSupport(t, r1.addr, d2)
	requireNearTokens(t, selectorVote, selectorStake.Uint64(), "selector vote is their reporter stake")
	requireOwnBondOnly(t, r1Vote, r1.bond, selectorStake, "later R1 vote")
	requireDisputeVoting(t, env.ctx, env.val0.Node, d2)
}
