package e2e_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	interchaintest "github.com/strangelove-ventures/interchaintest/v8"
	"github.com/strangelove-ventures/interchaintest/v8/chain/cosmos"
	"github.com/strangelove-ventures/interchaintest/v8/testutil"
	"github.com/stretchr/testify/require"
	"github.com/tellor-io/layer/e2e"
	layerutil "github.com/tellor-io/layer/testutil"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

const (
	payFromBondTruncationTxGas  = "500000"
	payFromBondTruncationTxFees = "50loya"
	// A rounding-short from-bond fill now rewrites the quote, slashes, jails,
	// and starts voting in the same propose tx. That path used 500551 gas
	// against the 500000 default, so this matches other fully paid dispute
	// e2e opens that already budget 1000000.
	payFromBondTruncationProposeGas  = "1000000"
	payFromBondTruncationProposeFees = "500loya"
	payFromBondSelectorStake         = 400 * 1e6
	payFromBondReporterStake         = 1_000 * 1e6
)

type disputeFeePayerInfo struct {
	Amount        string `json:"amount"`
	FromBond      bool   `json:"from_bond"`
	FromBondCamel bool   `json:"fromBond"`
}

func (p disputeFeePayerInfo) paidFromBond() bool {
	return p.FromBond || p.FromBondCamel
}

type disputeFeePayersResponse struct {
	Payers []struct {
		PayerAddress      string              `json:"payer_address"`
		PayerAddressCamel string              `json:"payerAddress"`
		PayerInfo         disputeFeePayerInfo `json:"payer_info"`
		PayerInfoCamel    disputeFeePayerInfo `json:"payerInfo"`
	} `json:"payers"`
}

type disputeVoteResultResponse struct {
	VoteResult      string `json:"vote_result"`
	VoteResultCamel string `json:"voteResult"`
}

// TestPayFromBondOpenRewritesShortUnbondAndAgainstPays covers the live-chain
// PayFromBond truncation hole.
//
// Three equal selectors split a major quote, so TruncateInt unbonds fewer loya
// than requested even at a 1:1 exchange rate. The disputed reporter has a single
// delegation, so the slash can still collect the rewritten quote.
//
// Before the patch, SetNewDispute stored the nominal quote, slashed and jailed
// immediately, and a later AGAINST payout asked the dispute module for coins it
// did not hold. A rounding-short from-bond fill now counts as fully paid: the
// dispute record is resized to the coins collected, the reporter is slashed for
// that amount, and AGAINST execution stays solvent without a filler payment.
//
// Team-only NO_QUORUM_MAJORITY_AGAINST and a later from-bond round both wait on
// the hardcoded two-day voting period, so this test uses the existing user+team
// AGAINST path after the rewritten open.
func TestPayFromBondOpenRewritesShortUnbondAndAgainstPays(t *testing.T) {
	require := require.New(t)
	cosmos.SetSDKConfig("tellor")

	chain, ic, ctx := e2e.SetupChain(t, 2, 0)
	defer ic.Close()

	validators, err := e2e.GetValidators(ctx, chain)
	require.NoError(err)
	val := validators[0]

	fundAmt := math.NewInt(10_000 * 1e6)
	reporterStake := sdk.NewCoin("loya", math.NewInt(payFromBondReporterStake))
	selectorStake := sdk.NewCoin("loya", math.NewInt(payFromBondSelectorStake))

	reporter := interchaintest.GetAndFundTestUsers(t, ctx, "pft_reporter", fundAmt, chain)[0]
	payer := interchaintest.GetAndFundTestUsers(t, ctx, "pft_payer", fundAmt, chain)[0]
	selectorA := interchaintest.GetAndFundTestUsers(t, ctx, "pft_selector_a", fundAmt, chain)[0]
	selectorB := interchaintest.GetAndFundTestUsers(t, ctx, "pft_selector_b", fundAmt, chain)[0]

	reporterAddr := reporter.FormattedAddress()
	payerAddr := payer.FormattedAddress()
	selectorAAddr := selectorA.FormattedAddress()
	selectorBAddr := selectorB.FormattedAddress()

	_, err = val.Node.ExecTx(ctx, reporterAddr, "staking", "delegate", val.ValAddr, reporterStake.String(),
		"--keyring-dir", val.Node.HomeDir(), "--gas", payFromBondTruncationTxGas, "--fees", payFromBondTruncationTxFees)
	require.NoError(err)
	for _, addr := range []string{payerAddr, selectorAAddr, selectorBAddr} {
		_, err = val.Node.ExecTx(ctx, addr, "staking", "delegate", val.ValAddr, selectorStake.String(),
			"--keyring-dir", val.Node.HomeDir(), "--gas", payFromBondTruncationTxGas, "--fees", payFromBondTruncationTxFees)
		require.NoError(err)
	}

	require.NoError(e2e.TurnOnMinting(ctx, chain, val.Node))
	require.NoError(testutil.WaitForBlocks(ctx, 5, val.Node))

	_, err = val.Node.ExecTx(ctx, reporterAddr, "reporter", "create-reporter", commissRate, "1000000", "pft_reporter",
		"--keyring-dir", val.Node.HomeDir())
	require.NoError(err)
	_, err = val.Node.ExecTx(ctx, payerAddr, "reporter", "create-reporter", commissRate, "1000000", "pft_payer",
		"--keyring-dir", val.Node.HomeDir())
	require.NoError(err)
	for _, addr := range []string{selectorAAddr, selectorBAddr} {
		_, err = val.Node.ExecTx(ctx, addr, "reporter", "select-reporter", payerAddr,
			"--keyring-dir", val.Node.HomeDir(), "--gas", payFromBondTruncationTxGas, "--fees", payFromBondTruncationTxFees)
		require.NoError(err)
	}

	tip := sdk.NewCoin("loya", math.NewInt(1_000_000))
	_, _, err = val.Node.Exec(ctx, val.Node.TxCommand(payerAddr, "oracle", "tip", bchQData, tip.String(),
		"--keyring-dir", val.Node.HomeDir()), val.Node.Chain.Config().Env)
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 1, val.Node))

	value := layerutil.EncodeValue(10000000.99)
	_, err = val.Node.ExecTx(ctx, reporterAddr, "oracle", "submit-value", bchQData, value,
		"--keyring-dir", val.Node.HomeDir())
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 3, val.Node))

	res, _, err := e2e.QueryWithTimeout(ctx, val.Node, "oracle", "get-reportsby-reporter", reporterAddr, "--page-limit", "1")
	require.NoError(err)
	var reports e2e.QueryMicroReportsResponse
	require.NoError(json.Unmarshal(res, &reports))
	require.NotEmpty(reports.MicroReports)
	report := reports.MicroReports[0]
	require.Equal(reporterAddr, report.Reporter)

	reportPower, err := strconv.ParseUint(report.Power, 10, 64)
	require.NoError(err)
	quote := disputeFeeFromReportPower(reportPower, 100)
	require.True(quote.IsPositive())

	payerSelectors := []string{payerAddr, selectorAAddr, selectorBAddr}
	payerStakeBefore := sumDelegations(t, ctx, chain, payerSelectors, val.ValAddr)
	require.True(payerStakeBefore.GTE(quote), "three selectors must cover the major quote")
	reporterStakeBefore := delegationTokens(t, ctx, chain, reporterAddr, val.ValAddr)
	require.True(reporterStakeBefore.GTE(quote))
	moduleBefore := disputeModuleBalance(t, ctx, chain)

	_, err = val.Node.ExecTx(ctx, payerAddr, "dispute", "propose-dispute",
		report.Reporter, report.MetaId, report.QueryID, "major", sdk.NewCoin("loya", quote).String(), "true",
		"--keyring-dir", val.Node.HomeDir(), "--gas", payFromBondTruncationProposeGas, "--fees", payFromBondTruncationProposeFees)
	require.NoError(err)

	opened := onlyDispute(t, queryDisputes(t, ctx, val.Node))
	payerStakeAfterOpen := sumDelegations(t, ctx, chain, payerSelectors, val.ValAddr)
	selectorDrop := payerStakeBefore.Sub(payerStakeAfterOpen)
	payerInfo := disputeFeePayer(t, ctx, val.Node, opened.DisputeId, payerAddr)
	collected := mustParseLoya(t, payerInfo.Amount)

	require.True(collected.IsPositive(), "from-bond open should escrow a positive fee")
	require.True(collected.LT(quote), "three-selector split should unbond fewer loya than the quote %s, collected %s", quote, collected)
	require.True(selectorDrop.Sub(collected).Abs().LTE(math.NewInt(5)),
		"selector stake fell %s, payer recorded %s", selectorDrop, collected)

	require.Equal("DISPUTE_STATUS_VOTING", opened.DisputeStatus)
	require.Equal(collected.String(), opened.FeeTotal)
	require.Equal(opened.FeeTotal, opened.SlashAmount)
	require.Equal(opened.FeeTotal, opened.DisputeFee)
	retained := mustParseLoya(t, opened.FeeTotal)
	require.True(retained.IsPositive())
	require.True(retained.LT(quote), "rewritten fee %s should stay below the original quote %s", retained, quote)
	burn := math.LegacyNewDecFromInt(retained).Quo(math.LegacyNewDec(20)).TruncateInt()
	require.Equal(burn.String(), opened.BurnAmount)
	require.False(opened.PendingExecution)

	require.True(payerInfo.paidFromBond())
	require.Equal(collected.String(), payerInfo.Amount)

	require.True(reporterJailed(t, ctx, val.Node, reporterAddr), "rewritten from-bond fill should slash and jail the reporter")
	reporterStakeAfterSlash := reporterBondedOrZero(t, ctx, chain, reporterAddr, val.ValAddr)
	slashCollected := reporterStakeBefore.Sub(reporterStakeAfterSlash)
	require.True(slashCollected.GTE(retained.QuoRaw(2)), "slash should escrow the reporter stake")

	moduleAfterOpen := disputeModuleBalance(t, ctx, chain).Sub(moduleBefore)
	require.True(moduleAfterOpen.Sub(retained.Add(retained)).Abs().LTE(math.NewInt(5)),
		"module holds %s after rewrite, want fee plus slash %s", moduleAfterOpen, retained.Add(retained))
	require.True(!disputeModuleBalance(t, ctx, chain).IsNegative())

	// Team-only AGAINST cannot reach quorum before the two-day vote end, so this
	// uses the same user+team AGAINST path as TestMajorDisputeAgainst.
	_, err = val.Node.ExecTx(ctx, payerAddr, "dispute", "vote", opened.DisputeId, "vote-against",
		"--keyring-dir", val.Node.HomeDir(), "--gas", payFromBondTruncationTxGas, "--fees", payFromBondTruncationTxFees)
	require.NoError(err)
	_, err = val.Node.ExecTx(ctx, "team", "dispute", "vote", opened.DisputeId, "vote-against",
		"--keyring-dir", val.Node.HomeDir(), "--gas", payFromBondTruncationTxGas, "--fees", payFromBondTruncationTxFees)
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 2, val.Node))

	settled := onlyDispute(t, queryDisputes(t, ctx, val.Node))
	require.Equal("DISPUTE_STATUS_RESOLVED", settled.DisputeStatus)
	require.False(settled.PendingExecution)
	voteResult := disputeVoteResult(t, ctx, val.Node, settled.DisputeId)
	require.True(voteResult == "AGAINST" || voteResult == "VOTE_RESULT_AGAINST",
		"vote result %q", voteResult)

	reporterStakeAfterAgainst := delegationTokens(t, ctx, chain, reporterAddr, val.ValAddr)
	wantReturn := retained.Add(retained.Sub(burn))
	gotReturn := reporterStakeAfterAgainst.Sub(reporterStakeAfterSlash)
	require.True(gotReturn.Sub(wantReturn).Abs().LTE(math.NewInt(5)),
		"AGAINST should return escrow plus 95%% of the fee: got %s want %s", gotReturn, wantReturn)
	require.True(!disputeModuleBalance(t, ctx, chain).IsNegative())

	_, err = val.Node.ExecTx(ctx, reporterAddr, "reporter", "unjail-reporter", reporterAddr,
		"--keyring-dir", val.Node.HomeDir(), "--gas", payFromBondTruncationTxGas, "--fees", payFromBondTruncationTxFees)
	require.NoError(err)
	require.NoError(testutil.WaitForBlocks(ctx, 1, val.Node))
	require.False(reporterJailed(t, ctx, val.Node, reporterAddr))
}

func onlyDispute(t *testing.T, disputes e2e.Disputes2) e2e.MetaData2 {
	t.Helper()
	require.Len(t, disputes.Disputes, 1)
	return disputes.Disputes[0].Metadata
}

func sumDelegations(t *testing.T, ctx context.Context, chain *cosmos.CosmosChain, delegators []string, valAddr string) math.Int {
	t.Helper()
	total := math.ZeroInt()
	for _, delegator := range delegators {
		total = total.Add(delegationTokens(t, ctx, chain, delegator, valAddr))
	}
	return total
}

func reporterBondedOrZero(t *testing.T, ctx context.Context, chain *cosmos.CosmosChain, delegator, valAddr string) math.Int {
	t.Helper()
	dels, err := chain.StakingQueryDelegations(ctx, delegator)
	if err != nil {
		return math.ZeroInt()
	}
	total := math.ZeroInt()
	for _, del := range dels {
		if del.Delegation.ValidatorAddress != valAddr {
			continue
		}
		total = total.Add(del.Balance.Amount)
	}
	return total
}

func disputeModuleBalance(t *testing.T, ctx context.Context, chain *cosmos.CosmosChain) math.Int {
	t.Helper()
	bal, err := chain.BankQueryBalance(ctx, authtypes.NewModuleAddress("dispute").String(), "loya")
	require.NoError(t, err)
	return bal
}

func disputeFeePayer(t *testing.T, ctx context.Context, node *cosmos.ChainNode, disputeID, payerAddr string) disputeFeePayerInfo {
	t.Helper()
	res, _, err := e2e.QueryWithTimeout(ctx, node, "dispute", "dispute-fee-payers", disputeID)
	require.NoError(t, err)
	var payers disputeFeePayersResponse
	require.NoError(t, json.Unmarshal(res, &payers))
	for _, payer := range payers.Payers {
		addr := payer.PayerAddress
		if addr == "" {
			addr = payer.PayerAddressCamel
		}
		if addr != payerAddr {
			continue
		}
		info := payer.PayerInfo
		if info.Amount == "" {
			info = payer.PayerInfoCamel
		}
		return info
	}
	require.FailNow(t, "payer %s not found on dispute %s", payerAddr, disputeID)
	return disputeFeePayerInfo{}
}

func reporterJailed(t *testing.T, ctx context.Context, node *cosmos.ChainNode, reporterAddr string) bool {
	t.Helper()
	res, _, err := e2e.QueryWithTimeout(ctx, node, "reporter", "reporter", reporterAddr)
	require.NoError(t, err)
	var reporter e2e.QueryReporterResponse
	require.NoError(t, json.Unmarshal(res, &reporter))
	require.NotNil(t, reporter.Reporter)
	require.NotNil(t, reporter.Reporter.Metadata)
	return reporter.Reporter.Metadata.Jailed
}

func disputeVoteResult(t *testing.T, ctx context.Context, node *cosmos.ChainNode, disputeID string) string {
	t.Helper()
	res, _, err := e2e.QueryWithTimeout(ctx, node, "dispute", "vote-result", disputeID)
	require.NoError(t, err)
	var vote disputeVoteResultResponse
	if err := json.Unmarshal(res, &vote); err == nil {
		if vote.VoteResult != "" {
			return vote.VoteResult
		}
		if vote.VoteResultCamel != "" {
			return vote.VoteResultCamel
		}
	}
	var numeric struct {
		VoteResult      int `json:"vote_result"`
		VoteResultCamel int `json:"voteResult"`
	}
	require.NoError(t, json.Unmarshal(res, &numeric))
	result := numeric.VoteResult
	if result == 0 {
		result = numeric.VoteResultCamel
	}
	switch result {
	case 2:
		return "AGAINST"
	default:
		return strconv.Itoa(result)
	}
}
