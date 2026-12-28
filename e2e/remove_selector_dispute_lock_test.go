package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	interchaintest "github.com/strangelove-ventures/interchaintest/v8"
	"github.com/strangelove-ventures/interchaintest/v8/chain/cosmos"
	"github.com/strangelove-ventures/interchaintest/v8/testutil"
	"github.com/stretchr/testify/require"
	"github.com/tellor-io/layer/e2e"
	layerutil "github.com/tellor-io/layer/testutil"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

type querySelectionsToResponse struct {
	Reporter   string `json:"reporter"`
	Selections []struct {
		Selector           string    `json:"selector"`
		DisputeLockedUntil time.Time `json:"dispute_locked_until"`
		LockedUntilTime    time.Time `json:"locked_until_time"`
	} `json:"selections"`
}

// TestRemoveSelectorDisputeLockAndRecreateE2E checks the RemoveSelector bug:
// a below-min selector on a full reporter could be deleted and recreated, which
// rewrote dispute-height reporter ownership, dropped the dispute lock, and let
// the same stake land in a second open report.
//
// The selector starts on reporter B so B has a pre-dispute snapshot, switches to
// reporter A, and A reports. After a minor dispute locks the selector:
//  1. RemoveSelector is rejected while A still has an open query commitment.
//  2. After the window closes, RemoveSelector succeeds even though the selector
//     is dispute-locked.
//  3. Recreating the selection on B restores DisputeLockedUntil, so B's live
//     power still excludes the selector.
//  4. B's dispute vote does not pick up a second copy of the selector's stake,
//     and a locked selector vote still carries no reporter-group power.
func TestRemoveSelectorDisputeLockAndRecreateE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping remove-selector dispute-lock e2e in short mode")
	}

	require := require.New(t)
	cosmos.SetSDKConfig("tellor")

	genesis := append(e2e.CreateStandardGenesis(),
		cosmos.NewGenesisKV("app_state.reporter.params.max_selectors", "2"),
		// Keep the SpotPrice commitment open long enough for the next tx to land
		// inside the window after submit-value returns.
		cosmos.NewGenesisKV("app_state.registry.dataspec.0.report_block_window", "20"),
	)
	config := e2e.DefaultSetupConfig()
	config.NumValidators = 2
	config.NumFullNodes = 0
	config.ModifyGenesis = genesis
	chain, ic, ctx := e2e.SetupChainWithCustomConfig(t, config)
	defer ic.Close()

	validators, err := e2e.GetValidators(ctx, chain)
	require.NoError(err)
	require.GreaterOrEqual(len(validators), 2)
	reporterA, reporterB := validators[0], validators[1]

	require.NoError(e2e.TurnOnMinting(ctx, chain, reporterA.Node))
	require.NoError(testutil.WaitForBlocks(ctx, 7, reporterA.Node))

	_, err = reporterA.Node.ExecTx(ctx, reporterA.AccAddr, "reporter", "create-reporter", commissRate, "5000000",
		"remove_sel_a", "--keyring-dir", reporterA.Node.HomeDir())
	require.NoError(err)
	_, err = reporterB.Node.ExecTx(ctx, reporterB.AccAddr, "reporter", "create-reporter", commissRate, "1000000",
		"remove_sel_b", "--keyring-dir", reporterB.Node.HomeDir())
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, reporterA.Node))

	selectorFund := math.NewInt(5_000 * 1e6)
	selector := interchaintest.GetAndFundTestUsers(t, ctx, "remove_sel_selector", selectorFund, chain)[0]
	selectorAddr := selector.FormattedAddress()
	delegateAmt := sdk.NewCoin("loya", math.NewInt(10*1e6))
	_, err = reporterA.Node.ExecTx(ctx, selectorAddr, "staking", "delegate", reporterA.ValAddr, delegateAmt.String(),
		"--keyring-dir", reporterA.Node.HomeDir(), "--fees", "10loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, reporterA.Node))

	_, err = reporterA.Node.ExecTx(ctx, selectorAddr, "reporter", "select-reporter", reporterB.AccAddr,
		"--keyring-dir", reporterA.Node.HomeDir(), "--fees", "5loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, reporterA.Node))

	tip := sdk.NewCoin("loya", peelRevoteTipAmt)
	submitSpotPriceReport(t, ctx, reporterB, bnbQData, tip)
	// B's SpotPrice window is 20 blocks; wait it out so the later switch can finalize
	// on A's first report.
	require.NoError(testutil.WaitForBlocks(ctx, 22, reporterA.Node))

	// The selector key was created on validator 0, so switch-reporter must be
	// signed from reporter A's node even though the selector currently reports to B.
	_, err = reporterA.Node.ExecTx(ctx, selectorAddr, "reporter", "switch-reporter", reporterA.AccAddr,
		"--keyring-dir", reporterA.Node.HomeDir(), "--fees", "5loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, reporterA.Node))
	resPending, _, err := e2e.QueryWithTimeout(ctx, reporterA.Node, "reporter", "selector-reporter", selectorAddr)
	require.NoError(err)
	var selectorPending e2e.QuerySelectorReporterResponse
	require.NoError(json.Unmarshal(resPending, &selectorPending))
	require.Equal(reporterB.AccAddr, selectorPending.Reporter, "switch must stay pending until reporter A reports")

	submitSpotPriceReport(t, ctx, reporterA, xrpQData, tip)
	waitSelectorOnReporter(t, ctx, reporterA.Node, selectorAddr, reporterA.AccAddr, 10)

	stakeBAfterLeave, err := e2e.QueryReporterPower(ctx, reporterA.Node, reporterB.AccAddr)
	require.NoError(err)

	unbond := sdk.NewCoin("loya", math.NewInt(6*1e6))
	_, err = reporterA.Node.ExecTx(ctx, selectorAddr, "staking", "unbond", reporterA.ValAddr, unbond.String(),
		"--keyring-dir", reporterA.Node.HomeDir(), "--gas", "500000", "--fees", "50loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, reporterA.Node))
	remainingStake, err := queryDelegationAmount(ctx, chain, selectorAddr, reporterA.ValAddr)
	require.NoError(err)
	require.True(remainingStake.LT(math.NewInt(5*1e6)), "selector must fall below reporter A's minimum")
	require.True(remainingStake.GTE(math.NewInt(1*1e6)), "selector must still meet reporter B's minimum")

	submitSpotPriceReportWithoutWait(t, ctx, reporterA, solQData, tip)
	_, err = reporterB.Node.ExecTx(ctx, reporterB.AccAddr, "reporter", "remove-selector", selectorAddr,
		"--keyring-dir", reporterB.Node.HomeDir(), "--gas", "500000", "--fees", "50loya")
	require.Error(err, "RemoveSelector must fail while reporter A still has an open query commitment")
	require.ErrorContains(err, "open query commitments")
	res, _, err := e2e.QueryWithTimeout(ctx, reporterA.Node, "reporter", "selector-reporter", selectorAddr)
	require.NoError(err)
	var stillOnA e2e.QuerySelectorReporterResponse
	require.NoError(json.Unmarshal(res, &stillOnA))
	require.Equal(reporterA.AccAddr, stillOnA.Reporter)

	require.NoError(testutil.WaitForBlocks(ctx, 22, reporterA.Node))
	disputedReport := latestReporterReport(t, ctx, reporterA.Node, reporterA.AccAddr)
	require.Equal(solQId, disputedReport.QueryID)
	reportPower, err := strconv.ParseUint(disputedReport.Power, 10, 64)
	require.NoError(err)
	require.Greater(reportPower, stakeBAfterLeave, "reporter A report power should include the selector")

	tipSelector(t, ctx, reporterA, selectorAddr, dogeQData, tip)
	disputeID := proposeFullDispute(t, ctx, reporterA.Node, reporterA.AccAddr, disputedReport, "minor", minorDisputeFeeFromReportPower)
	lockedUntil := selectorDisputeLockedUntil(t, ctx, reporterA.Node, reporterA.AccAddr, selectorAddr)
	require.True(lockedUntil.After(time.Now().UTC()), "minor dispute must lock the selector: %s", lockedUntil)

	require.NoError(execDisputeVote(ctx, reporterA.Node, reporterA.AccAddr, disputeID, "vote-support"))
	require.NoError(testutil.WaitForBlocks(ctx, 2, reporterA.Node))
	afterAVote, err := fetchReporterTally(ctx, reporterA.Node, disputeID)
	require.NoError(err)
	require.GreaterOrEqual(afterAVote.totalPowerVoted, reportTokenFloor(reportPower),
		"reporter A vote must include the selector snapshot")

	_, err = reporterB.Node.ExecTx(ctx, reporterB.AccAddr, "reporter", "remove-selector", selectorAddr,
		"--keyring-dir", reporterB.Node.HomeDir(), "--gas", "500000", "--fees", "50loya")
	require.NoError(err, "RemoveSelector must succeed for a dispute-locked, below-min selector after commitments close")
	require.NoError(testutil.WaitForBlocks(ctx, 2, reporterA.Node))
	_, _, err = e2e.QueryWithTimeout(ctx, reporterA.Node, "reporter", "selector-reporter", selectorAddr)
	require.Error(err, "selection row must be gone after RemoveSelector")

	_, err = reporterA.Node.ExecTx(ctx, selectorAddr, "reporter", "select-reporter", reporterB.AccAddr,
		"--keyring-dir", reporterA.Node.HomeDir(), "--fees", "5loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, reporterA.Node))
	res, _, err = e2e.QueryWithTimeout(ctx, reporterA.Node, "reporter", "selector-reporter", selectorAddr)
	require.NoError(err)
	var rejoined e2e.QuerySelectorReporterResponse
	require.NoError(json.Unmarshal(res, &rejoined))
	require.Equal(reporterB.AccAddr, rejoined.Reporter)

	restoredUntil := selectorDisputeLockedUntil(t, ctx, reporterA.Node, reporterB.AccAddr, selectorAddr)
	require.True(restoredUntil.After(time.Now().UTC()),
		"recreated selection must restore the dispute lock, got %s", restoredUntil)
	require.False(restoredUntil.Before(lockedUntil.Add(-time.Second)),
		"restored lock %s must not be earlier than the original lock %s", restoredUntil, lockedUntil)

	stakeBLocked, err := e2e.QueryReporterPower(ctx, reporterA.Node, reporterB.AccAddr)
	require.NoError(err)
	require.Equal(stakeBAfterLeave, stakeBLocked,
		"recreated dispute-locked selector must not count toward reporter B live power")

	// Reporter B's key was created on validator 1, so this vote must be signed
	// from reporter B's node. Queries can still go through reporter A's node.
	require.NoError(execDisputeVote(ctx, reporterB.Node, reporterB.AccAddr, disputeID, "vote-against"))
	require.NoError(testutil.WaitForBlocks(ctx, 2, reporterA.Node))
	afterBVote, err := fetchReporterTally(ctx, reporterA.Node, disputeID)
	require.NoError(err)
	bAdded := afterBVote.totalPowerVoted - afterAVote.totalPowerVoted
	bExpected := reportTokenFloor(stakeBAfterLeave)
	requireNearTokens(t, bAdded, bExpected,
		"reporter B vote must be B's own dispute-height snapshot")
	require.Less(bAdded, bExpected+remainingStake.Uint64(),
		"reporter B must not gain a second copy of the selector stake: added %d expected %d selector %s",
		bAdded, bExpected, remainingStake)

	txHash, err := execDisputeVoteTx(ctx, reporterA.Node, selectorAddr, disputeID, "vote-against")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, reporterA.Node))
	afterSelectorVote, err := fetchReporterTally(ctx, reporterA.Node, disputeID)
	require.NoError(err)
	require.Equal(afterBVote.totalPowerVoted, afterSelectorVote.totalPowerVoted,
		"dispute-locked selector vote must not add reporter-group stake")
	require.Less(voteTxReporterPower(t, ctx, reporterA.Node, txHash), remainingStake.Uint64(),
		"dispute-locked selector vote power must stay below the selector's bonded stake")

	requireDisputeVoting(t, ctx, reporterA.Node, disputeID)
	fmt.Println("remove-selector dispute lock recreate e2e completed; remaining selector stake", remainingStake)
}

func submitSpotPriceReportWithoutWait(t *testing.T, ctx context.Context, val e2e.ValidatorInfo, qData string, tip sdk.Coin) {
	t.Helper()
	require := require.New(t)
	spotValue := layerutil.EncodeValue(50000.99)

	require.NoError(testutil.WaitForBlocks(ctx, 1, val.Node))
	_, _, err := val.Node.Exec(ctx,
		val.Node.TxCommand(val.AccAddr, "oracle", "tip", qData, tip.String(), "--fees", "25loya", "--keyring-dir", val.Node.HomeDir()),
		val.Node.Chain.Config().Env,
	)
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 1, val.Node))
	_, err = val.Node.ExecTx(ctx, val.AccAddr, "oracle", "submit-value", qData, spotValue,
		"--keyring-dir", val.Node.HomeDir(), "--gas", "500000", "--fees", "25loya")
	require.NoError(err)
}

func waitSelectorOnReporter(t *testing.T, ctx context.Context, node *cosmos.ChainNode, selectorAddr, reporterAddr string, maxBlocks int) {
	t.Helper()
	require := require.New(t)
	for i := 0; i < maxBlocks; i++ {
		res, _, err := e2e.QueryWithTimeout(ctx, node, "reporter", "selector-reporter", selectorAddr)
		if err == nil {
			var sel e2e.QuerySelectorReporterResponse
			require.NoError(json.Unmarshal(res, &sel))
			if sel.Reporter == reporterAddr {
				return
			}
		}
		require.NoError(testutil.WaitForBlocks(ctx, 1, node))
	}
	require.Failf("selector did not land on reporter", "selector %s reporter %s", selectorAddr, reporterAddr)
}

func selectorDisputeLockedUntil(t *testing.T, ctx context.Context, node *cosmos.ChainNode, reporterAddr, selectorAddr string) time.Time {
	t.Helper()
	require := require.New(t)
	res, _, err := e2e.QueryWithTimeout(ctx, node, "reporter", "selections-to", reporterAddr)
	require.NoError(err)
	var out querySelectionsToResponse
	require.NoError(json.Unmarshal(res, &out))
	for _, sel := range out.Selections {
		if sel.Selector == selectorAddr {
			return sel.DisputeLockedUntil
		}
	}
	require.Failf("selector missing from selections-to", "reporter %s selector %s body %s", reporterAddr, selectorAddr, string(res))
	return time.Time{}
}
