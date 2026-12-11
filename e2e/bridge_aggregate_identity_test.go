package e2e_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/strangelove-ventures/interchaintest/v8"
	"github.com/strangelove-ventures/interchaintest/v8/chain/cosmos"
	"github.com/strangelove-ventures/interchaintest/v8/testutil"
	"github.com/stretchr/testify/require"
	"github.com/tellor-io/layer/e2e"
	"github.com/tellor-io/layer/utils"
	registrytypes "github.com/tellor-io/layer/x/registry/types"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// Same shape as the bridge deposit value used by the keeper tests.
const bridgeDepositValue = "000000000000000000000000e18deb4baeddfbee123d10912a413460f0b35cf900000000000000000000000000000000000000000000000000000000000000800000000000000000000000000000000000000000000000008ac7230489e800000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000002d74656c6c6f7231686561767967727167326133683465646c6730617a6e6836687966366539743978666775666c00000000000000000000000000000000000000"

// A direct first report uses TokenBridgeDepositQuery, which hardcodes a 2000-block
// window. Tipping creates the query from the data spec, so the test chain registers
// TRBBridgeV2 with this shorter window.
const bridgeReportWindow = 100

type currentQueryResponse struct {
	Query *e2e.QueryMeta `json:"query"`
}

// A high-power bridge report is followed by a low-power report of the same value in
// the expiration block. That report is aggregated with the query, and the high-power
// reporter stays AggregateReporter. The window is not extended. A fully paid Warning
// on the low-power echo leaves the aggregate unflagged. The same Warning on the
// high-power report flags it.
//
// Rebuild the image first so the container includes this change:
//
//	make docker-image
//
// Then, from e2e/:
//
//	go test -count=1 -timeout 20m -v -run TestLastLowPowerBridgeReportAggregatesAtExpiration
func TestLastLowPowerBridgeReportAggregatesAtExpiration(t *testing.T) {
	cosmos.SetSDKConfig("tellor")

	config := e2e.DefaultSetupConfig()
	// dataspec.1 is the bridge spec. Point it at TRBBridgeV2 with a short window.
	config.ModifyGenesis = append(config.ModifyGenesis,
		cosmos.NewGenesisKV("app_state.registry.dataspec.1.query_type", "trbbridgev2"),
		cosmos.NewGenesisKV("app_state.registry.dataspec.1.report_block_window", strconv.Itoa(bridgeReportWindow)),
	)
	chain, _, ctx := e2e.SetupChainWithCustomConfig(t, config)
	validators, err := e2e.GetValidators(ctx, chain)
	require.NoError(t, err)
	require.Len(t, validators, 2)
	high, low := validators[0], validators[1]

	for i, val := range validators {
		_, err := val.Node.ExecTx(ctx, val.AccAddr,
			"reporter", "create-reporter", "0.1", "1000000", fmt.Sprintf("bridge_rep_%d", i),
			"--keyring-dir", val.Node.HomeDir(),
			"--gas", "500000", "--fees", "50loya",
		)
		require.NoError(t, err)
	}

	// Extra stake on the first reporter so its power is strictly higher.
	user := interchaintest.GetAndFundTestUsers(t, ctx, "bridge-selector", math.NewInt(200_000*1e6), chain)[0]
	_, err = high.Node.ExecTx(ctx, user.FormattedAddress(),
		"staking", "delegate", high.ValAddr, sdk.NewCoin("loya", math.NewInt(100_000*1e6)).String(),
		"--keyring-dir", high.Node.HomeDir(), "--gas", "500000", "--fees", "50loya",
	)
	require.NoError(t, err)
	_, err = high.Node.ExecTx(ctx, user.FormattedAddress(),
		"reporter", "select-reporter", high.AccAddr,
		"--keyring-dir", high.Node.HomeDir(), "--gas", "400000", "--fees", "20loya",
	)
	require.NoError(t, err)
	require.NoError(t, testutil.WaitForBlocks(ctx, 2, high.Node))

	highPower, err := e2e.QueryReporterPower(ctx, high.Node, high.AccAddr)
	require.NoError(t, err)
	lowPower, err := e2e.QueryReporterPower(ctx, low.Node, low.AccAddr)
	require.NoError(t, err)
	require.Greater(t, highPower, lowPower)

	spec := registrytypes.DataSpec{AbiComponents: []*registrytypes.ABIComponent{
		{Name: "toLayer", FieldType: "bool"},
		{Name: "depositId", FieldType: "uint256"},
	}}
	queryDataBz, err := spec.EncodeData("TRBBridgeV2", `["true","42"]`)
	require.NoError(t, err)
	queryData := hex.EncodeToString(queryDataBz)
	queryIDBytes := utils.QueryIDFromData(queryDataBz)
	queryID := hex.EncodeToString(queryIDBytes)

	// Tip opens the query from the spec window. A report before this tip would
	// ignore the spec and open the hardcoded 2000-block window.
	tip := sdk.NewCoin("loya", math.NewInt(1_000_000))
	_, err = high.Node.ExecTx(ctx, high.AccAddr,
		"oracle", "tip", queryData, tip.String(),
		"--keyring-dir", high.Node.HomeDir(),
		"--gas", "400000", "--fees", "20loya",
	)
	require.NoError(t, err)

	_, err = high.Node.ExecTx(ctx, high.AccAddr,
		"oracle", "submit-value", queryData, bridgeDepositValue,
		"--keyring-dir", high.Node.HomeDir(),
		"--gas", "500000", "--fees", "25loya",
	)
	require.NoError(t, err)

	res, _, err := e2e.QueryWithTimeout(ctx, high.Node, "oracle", "get-current-query-by-query-id", queryID)
	require.NoError(t, err)
	var opened currentQueryResponse
	require.NoError(t, json.Unmarshal(res, &opened))
	require.NotNil(t, opened.Query)
	require.Equal(t, strconv.Itoa(bridgeReportWindow), opened.Query.RegistrySpecBlockWindow)
	expiration, err := strconv.ParseInt(opened.Query.Expiration, 10, 64)
	require.NoError(t, err)
	metaID := opened.Query.Id
	t.Logf("bridge query %s meta %s expires at %d (window %d)", queryID, metaID, expiration, bridgeReportWindow)

	highReport := latestReportForReporter(t, ctx, high.Node, high.AccAddr, queryData)
	require.Equal(t, metaID, highReport.MetaId)

	// Broadcast while the last committed height is expiration-1, so the tx is
	// in the mempool for the expiration block.
	submitCmd := low.Node.TxCommand(low.AccAddr,
		"oracle", "submit-value", queryData, bridgeDepositValue,
		"--keyring-dir", low.Node.HomeDir(),
		"--broadcast-mode", "sync",
		"--gas", "500000", "--fees", "25loya",
	)
	waitUntilHeight(t, ctx, low.Node, expiration-1)
	stdout, _, err := low.Node.Exec(ctx, submitCmd, low.Node.Chain.Config().Env)
	require.NoError(t, err)
	_, err = e2e.GetTxHashFromExec(stdout)
	require.NoError(t, err)

	require.NoError(t, testutil.WaitForBlocks(ctx, 2, low.Node))

	lowReport := latestReportForReporter(t, ctx, low.Node, low.AccAddr, queryData)
	require.Equal(t, strconv.FormatInt(expiration, 10), lowReport.BlockNumber,
		"low-power report missed the expiration block")
	require.Equal(t, metaID, lowReport.MetaId, "expiration-height report opened another window")

	aggRes, _, err := e2e.QueryWithTimeout(ctx, high.Node, "oracle", "get-current-aggregate-report", queryID)
	require.NoError(t, err)
	var agg e2e.QueryGetCurrentAggregateReportResponse
	require.NoError(t, json.Unmarshal(aggRes, &agg))
	require.NotNil(t, agg.Aggregate)
	require.Equal(t, high.AccAddr, agg.Aggregate.AggregateReporter)
	require.Equal(t, metaID, agg.Aggregate.MetaId)
	require.Equal(t, strconv.FormatInt(expiration, 10), agg.Aggregate.Height)
	require.Equal(t, highReport.BlockNumber, agg.Aggregate.MicroHeight)

	highReportPower, err := strconv.ParseUint(highReport.Power, 10, 64)
	require.NoError(t, err)
	lowReportPower, err := strconv.ParseUint(lowReport.Power, 10, 64)
	require.NoError(t, err)
	require.Equal(t, strconv.FormatUint(highReportPower+lowReportPower, 10), agg.Aggregate.AggregatePower)
	require.False(t, agg.Aggregate.Flagged)

	_, _, err = e2e.QueryWithTimeout(ctx, high.Node, "oracle", "get-current-query-by-query-id", queryID)
	require.Error(t, err, "query should be removed at expiration, not extended by another %d blocks", bridgeReportWindow)

	// Warning fee is 1% of power * 1_000_000 loya. Pay it in full from liquid so
	// SlashAndJailReporter runs and would flag a matching aggregate.
	lowFee := warningFeeLoya(lowReportPower)
	highFee := warningFeeLoya(highReportPower)
	disputer := interchaintest.GetAndFundTestUsers(t, ctx, "echo-disputer", lowFee.Add(highFee).Add(math.NewInt(1_000_000)), chain)[0]

	proposeFullWarning(t, ctx, high, disputer.FormattedAddress(), lowReport)
	echoDispute := disputeForReporter(t, queryDisputes(t, ctx, high.Node), low.AccAddr)
	require.Equal(t, "DISPUTE_STATUS_VOTING", echoDispute.DisputeStatus)
	require.Equal(t, echoDispute.DisputeFee, echoDispute.FeeTotal)

	still := currentAggregate(t, ctx, high.Node, queryID)
	require.False(t, still.Flagged, "warning on the low-power echo flagged the aggregate")
	require.Equal(t, high.AccAddr, still.AggregateReporter)
	require.Equal(t, highReport.BlockNumber, still.MicroHeight)

	proposeFullWarning(t, ctx, high, disputer.FormattedAddress(), highReport)
	ownerDispute := disputeForReporter(t, queryDisputes(t, ctx, high.Node), high.AccAddr)
	require.Equal(t, "DISPUTE_STATUS_VOTING", ownerDispute.DisputeStatus)

	flagged := currentAggregate(t, ctx, high.Node, queryID)
	require.True(t, flagged.Flagged)
	require.Equal(t, high.AccAddr, flagged.AggregateReporter)
}

// warningFeeLoya is the Warning dispute fee: 1% of reporting power times 1_000_000 loya.
func warningFeeLoya(power uint64) math.Int {
	return math.NewIntFromUint64(power).MulRaw(10_000)
}

func currentAggregate(t *testing.T, ctx context.Context, node *cosmos.ChainNode, queryID string) e2e.Aggregate {
	t.Helper()
	res, _, err := e2e.QueryWithTimeout(ctx, node, "oracle", "get-current-aggregate-report", queryID)
	require.NoError(t, err)
	var agg e2e.QueryGetCurrentAggregateReportResponse
	require.NoError(t, json.Unmarshal(res, &agg))
	require.NotNil(t, agg.Aggregate)
	return *agg.Aggregate
}

func proposeFullWarning(t *testing.T, ctx context.Context, val e2e.ValidatorInfo, disputer string, report e2e.MicroReport) {
	t.Helper()
	power, err := strconv.ParseUint(report.Power, 10, 64)
	require.NoError(t, err)
	_, err = val.Node.ExecTx(ctx, disputer,
		"dispute", "propose-dispute", report.Reporter, report.MetaId, report.QueryID,
		"warning", warningFeeLoya(power).String()+"loya", "false",
		"--keyring-dir", val.Node.HomeDir(), "--gas", "1000000", "--fees", "500loya",
	)
	require.NoError(t, err)
	require.NoError(t, testutil.WaitForBlocks(ctx, 1, val.Node))
}

func disputeForReporter(t *testing.T, disputes e2e.Disputes2, reporter string) e2e.MetaData2 {
	t.Helper()
	for _, dispute := range disputes.Disputes {
		if dispute.Metadata.InitialEvidence.Reporter == reporter {
			return dispute.Metadata
		}
	}
	require.FailNowf(t, "missing dispute", "no dispute for reporter %s", reporter)
	return e2e.MetaData2{}
}

func waitUntilHeight(t *testing.T, ctx context.Context, node *cosmos.ChainNode, target int64) {
	t.Helper()
	for {
		height, err := node.Height(ctx)
		require.NoError(t, err)
		if height == target {
			return
		}
		if height > target {
			require.FailNowf(t, "overshot target height", "height %d target %d", height, target)
		}
		gap := target - height
		if gap > 5 {
			require.NoError(t, testutil.WaitForBlocks(ctx, int(gap-2), node))
			continue
		}
		time.Sleep(200 * time.Millisecond)
	}
}
