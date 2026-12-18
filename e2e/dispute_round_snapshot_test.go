package e2e_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	interchaintest "github.com/strangelove-ventures/interchaintest/v8"
	"github.com/strangelove-ventures/interchaintest/v8/chain/cosmos"
	"github.com/strangelove-ventures/interchaintest/v8/testutil"
	"github.com/stretchr/testify/require"
	"github.com/tellor-io/layer/e2e"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// TestDisputeOpenHeightSnapshotE2E checks the live-chain contract for a dispute's
// voting snapshot. The open block is BlockNumber and DisputeStartBlock. EndBlocker
// stores that block's tip total and bonded tokens, and later tips or delegations
// do not move the tally denominators. A vote reads tips and selector stake from
// that same height.
//
// A second round's own snapshot is covered by TestMultiRoundSnapshotsVotingPowerAtRoundOpen.
// Opening that round needs the previous vote to end unresolved, and the vote window is two days.
func TestDisputeOpenHeightSnapshotE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping dispute snapshot e2e in short mode")
	}

	require := require.New(t)
	cosmos.SetSDKConfig("tellor")

	chain, ic, ctx := e2e.SetupChain(t, 2, 0)
	defer ic.Close()

	validators, err := e2e.GetValidators(ctx, chain)
	require.NoError(err)
	require.GreaterOrEqual(len(validators), 2)
	val0 := validators[0]

	for i, val := range validators[:2] {
		_, err := val.Node.ExecTx(ctx, val.AccAddr, "reporter", "create-reporter", commissRate, "1000000",
			"snapshot_reporter_"+strconv.Itoa(i), "--keyring-dir", val.Node.HomeDir())
		require.NoError(err)
	}
	require.NoError(testutil.WaitForBlocks(ctx, 2, val0.Node))

	// Minting stays off so bonded tokens move only when this test delegates or a dispute slashes.
	selectorStake := math.NewInt(1_000 * 1e6)
	extraStake := math.NewInt(1_000 * 1e6)
	selector := interchaintest.GetAndFundTestUsers(t, ctx, "snapshot_selector", math.NewInt(5_000*1e6), chain)[0]
	selectorAddr := selector.FormattedAddress()
	_, err = val0.Node.ExecTx(ctx, selectorAddr, "staking", "delegate", val0.ValAddr, sdk.NewCoin("loya", selectorStake).String(),
		"--keyring-dir", val0.Node.HomeDir(), "--gas", "500000", "--fees", "50loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 1, val0.Node))
	_, err = val0.Node.ExecTx(ctx, selectorAddr, "reporter", "select-reporter", val0.AccAddr,
		"--keyring-dir", val0.Node.HomeDir(), "--fees", "5loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, val0.Node))

	tipper := interchaintest.GetAndFundTestUsers(t, ctx, "snapshot_tipper", math.NewInt(100*1e6), chain)[0]
	tipperAddr := tipper.FormattedAddress()
	firstTip := sdk.NewCoin("loya", math.NewInt(1_000_000))
	laterTip := sdk.NewCoin("loya", math.NewInt(10_000_000))

	// SpotPrice's report window is 2 blocks. A tip on an open query does not extend
	// it, so the tipper's tip has to land after the report. The dispute snapshot is
	// taken when the dispute opens, and this tip only has to be committed by then.
	submitSpotPriceReport(t, ctx, val0, bnbQData, sdk.NewCoin("loya", peelRevoteTipAmt))
	report := latestReporterReport(t, ctx, val0.Node, val0.AccAddr)
	selectorStakeBeforeDispute, err := queryDelegationAmount(ctx, chain, selectorAddr, val0.ValAddr)
	require.NoError(err)
	require.True(selectorStakeBeforeDispute.Equal(selectorStake))

	require.NoError(tipQuery(ctx, val0.Node, tipperAddr, bnbQData, firstTip))
	require.NoError(testutil.WaitForBlocks(ctx, 1, val0.Node))

	reportPower, err := strconv.ParseUint(report.Power, 10, 64)
	require.NoError(err)
	disputeFee := warningDisputeFeeFromReportPower(reportPower)
	disputer := interchaintest.GetAndFundTestUsers(t, ctx, "snapshot_disputer", disputeFee.Add(math.NewInt(100_000*1e6)), chain)[0]
	txHash, err := val0.Node.ExecTx(ctx, disputer.FormattedAddress(), "dispute", "propose-dispute",
		report.Reporter, report.MetaId, report.QueryID,
		"warning", sdk.NewCoin("loya", disputeFee).String(), notFromBond,
		"--keyring-dir", val0.Node.HomeDir(), "--gas", peelRevoteVoteGas, "--fees", peelRevoteVoteFees,
	)
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, val0.Node))

	openHeight := queryTxHeight(t, ctx, val0.Node, txHash)
	meta := disputeMeta(t, ctx, val0.Node, "1")
	require.Equal("1", meta.DisputeRound)
	require.Equal("DISPUTE_STATUS_VOTING", meta.DisputeStatus)
	require.Equal(openHeight, meta.BlockNumber, "voting power freezes at the height the dispute opens")
	require.Equal(openHeight, meta.DisputeStartBlock, "round start block is that same height")

	frozenTips := queryTipTotal(t, ctx, val0.Node)
	frozenUserTips := queryUserTipTotal(t, ctx, val0.Node, tipperAddr)
	frozenBonded := queryBondedTokens(t, ctx, val0.Node)
	require.True(frozenUserTips.IsPositive())
	require.True(frozenTips.GTE(frozenUserTips))

	// Tally reports zero group power until the first vote writes VoteCountsByGroup,
	// even after EndBlocker has stored BlockInfo.
	tipperVote, err := execDisputeVoteTx(ctx, val0.Node, tipperAddr, "1", "vote-support")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 1, val0.Node))
	tipperPower := voteTxReporterPower(t, ctx, val0.Node, tipperVote)
	require.Equal(frozenUserTips.Uint64(), tipperPower, "user vote power is the tip balance at the open height")

	userDenom, reporterDenom := tallyDenominators(t, ctx, val0.Node, "1")
	require.True(userDenom.Equal(frozenTips), "user tally denominator %s, tip total %s", userDenom, frozenTips)
	require.True(reporterDenom.Equal(frozenBonded), "reporter tally denominator %s, bonded tokens %s", reporterDenom, frozenBonded)

	require.NoError(tipQuery(ctx, val0.Node, tipperAddr, bnbQData, laterTip))
	require.NoError(testutil.WaitForBlocks(ctx, 1, val0.Node))
	_, err = val0.Node.ExecTx(ctx, selectorAddr, "staking", "delegate", val0.ValAddr, sdk.NewCoin("loya", extraStake).String(),
		"--keyring-dir", val0.Node.HomeDir(), "--gas", "500000", "--fees", "50loya")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, val0.Node))

	tipsAfter := queryTipTotal(t, ctx, val0.Node)
	userTipsAfter := queryUserTipTotal(t, ctx, val0.Node, tipperAddr)
	bondedAfter := queryBondedTokens(t, ctx, val0.Node)
	require.True(tipsAfter.GT(frozenTips))
	require.True(userTipsAfter.GT(frozenUserTips))
	bondedIncrease := bondedAfter.Sub(frozenBonded)
	require.True(bondedIncrease.GTE(extraStake.Sub(math.NewInt(1_000_000))) && bondedIncrease.LTE(extraStake.Add(math.NewInt(1_000_000))),
		"bonded tokens increased by %s, expected about %s", bondedIncrease, extraStake)

	userDenomAfter, reporterDenomAfter := tallyDenominators(t, ctx, val0.Node, "1")
	require.True(userDenomAfter.Equal(userDenom), "later tips must not change the user denominator")
	require.True(reporterDenomAfter.Equal(reporterDenom), "later delegations must not change the reporter denominator")
	require.NotEqual(userTipsAfter.Uint64(), tipperPower)

	selectorDelegationAfter, err := queryDelegationAmount(ctx, chain, selectorAddr, val0.ValAddr)
	require.NoError(err)
	require.True(selectorDelegationAfter.GT(selectorStakeBeforeDispute))

	selectorVote, err := execDisputeVoteTx(ctx, val0.Node, selectorAddr, "1", "vote-against")
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 1, val0.Node))
	selectorPower := math.NewIntFromUint64(voteTxReporterPower(t, ctx, val0.Node, selectorVote))
	require.True(selectorPower.IsPositive())
	require.True(selectorPower.LTE(selectorStakeBeforeDispute), "selector vote %s above open-height stake %s", selectorPower, selectorStakeBeforeDispute)
	require.True(selectorDelegationAfter.Sub(selectorPower).GT(extraStake.QuoRaw(2)),
		"selector vote %s must exclude the %s delegated after the dispute (live delegation %s)",
		selectorPower, extraStake, selectorDelegationAfter)

	requireDisputeVoting(t, ctx, val0.Node, "1")
}

func tipQuery(ctx context.Context, node *cosmos.ChainNode, from, queryData string, amount sdk.Coin) error {
	_, _, err := node.Exec(ctx,
		node.TxCommand(from, "oracle", "tip", queryData, amount.String(), "--fees", "25loya", "--keyring-dir", node.HomeDir()),
		node.Chain.Config().Env,
	)
	return err
}

func disputeMeta(t *testing.T, ctx context.Context, node *cosmos.ChainNode, disputeID string) e2e.MetaData2 {
	t.Helper()
	res, _, err := e2e.QueryWithTimeout(ctx, node, "dispute", "disputes")
	require.NoError(t, err)
	var disputes e2e.Disputes2
	require.NoError(t, json.Unmarshal(res, &disputes))
	for _, dispute := range disputes.Disputes {
		if dispute.DisputeID == disputeID {
			return dispute.Metadata
		}
	}
	require.Failf(t, "missing dispute", "dispute %s not in %s", disputeID, string(res))
	return e2e.MetaData2{}
}

func tallyDenominators(t *testing.T, ctx context.Context, node *cosmos.ChainNode, disputeID string) (users, reporters math.Int) {
	t.Helper()
	res, _, err := e2e.QueryWithTimeout(ctx, node, "dispute", "tally", disputeID)
	require.NoError(t, err)
	var tally e2e.QueryDisputesTallyResponse
	require.NoError(t, json.Unmarshal(res, &tally))
	require.NotNil(t, tally.Users)
	require.NotNil(t, tally.Reporters)
	return math.NewIntFromUint64(parseTallyUint64(tally.Users.TotalGroupPower)),
		math.NewIntFromUint64(parseTallyUint64(tally.Reporters.TotalGroupPower))
}

func queryTipTotal(t *testing.T, ctx context.Context, node *cosmos.ChainNode) math.Int {
	t.Helper()
	return queryLabeledInt(t, ctx, node, []string{"total_tips"}, "oracle", "get-tip-total")
}

func queryUserTipTotal(t *testing.T, ctx context.Context, node *cosmos.ChainNode, tipper string) math.Int {
	t.Helper()
	return queryLabeledInt(t, ctx, node, []string{"total_tips"}, "oracle", "get-user-tip-total", tipper)
}

func queryBondedTokens(t *testing.T, ctx context.Context, node *cosmos.ChainNode) math.Int {
	t.Helper()
	return queryLabeledInt(t, ctx, node, []string{"bonded_tokens"}, "staking", "pool")
}

func queryLabeledInt(t *testing.T, ctx context.Context, node *cosmos.ChainNode, keys []string, queryArgs ...string) math.Int {
	t.Helper()
	res, _, err := e2e.QueryWithTimeout(ctx, node, queryArgs...)
	require.NoError(t, err)
	amt, ok := findJSONInt(res, keys)
	require.Truef(t, ok, "missing %v in %s", keys, string(res))
	return amt
}

func queryTxHeight(t *testing.T, ctx context.Context, node *cosmos.ChainNode, txHash string) string {
	t.Helper()
	res, _, err := e2e.QueryWithTimeout(ctx, node, "tx", txHash)
	require.NoError(t, err)
	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(res, &body))
	if raw, ok := body["tx_response"]; ok {
		var inner map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &inner))
		if height := rawJSONString(inner["height"]); height != "" {
			return height
		}
	}
	height := rawJSONString(body["height"])
	require.NotEmptyf(t, height, "tx height missing from %s", string(res))
	return height
}

func findJSONInt(raw []byte, keys []string) (math.Int, bool) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return math.Int{}, false
	}
	found, ok := walkJSONForKey(value, keys)
	if !ok {
		return math.Int{}, false
	}
	text := strings.TrimSpace(found)
	if text == "" {
		return math.Int{}, false
	}
	amt, ok := math.NewIntFromString(text)
	return amt, ok
}

func walkJSONForKey(value any, keys []string) (string, bool) {
	switch typed := value.(type) {
	case map[string]any:
		for _, key := range keys {
			if child, ok := typed[key]; ok {
				if text, ok := jsonScalarString(child); ok {
					return text, true
				}
			}
		}
		for _, child := range typed {
			if text, ok := walkJSONForKey(child, keys); ok {
				return text, true
			}
		}
	case []any:
		for _, child := range typed {
			if text, ok := walkJSONForKey(child, keys); ok {
				return text, true
			}
		}
	}
	return "", false
}

func jsonScalarString(value any) (string, bool) {
	switch typed := value.(type) {
	case string:
		return typed, true
	case float64:
		return strconv.FormatInt(int64(typed), 10), true
	default:
		return "", false
	}
}

func rawJSONString(raw json.RawMessage) string {
	text := strings.TrimSpace(string(raw))
	text = strings.Trim(text, "\"")
	if text == "" || text == "null" {
		return ""
	}
	return text
}
