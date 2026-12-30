package integration_test

import (
	"math/rand"

	"github.com/tellor-io/layer/testutil/sample"
	disputetypes "github.com/tellor-io/layer/x/dispute/types"
	reportertypes "github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// Deliver through BaseApp so the SDK owns the transaction cache and rollback.
func (s *IntegrationTestSuite) deliverFundingTx(msg sdk.Msg, priv *secp256k1.PrivKey) error {
	txConfig := s.Setup.NewTxConfig()
	account := s.Setup.Accountkeeper.GetAccount(s.Setup.Ctx, sdk.AccAddress(priv.PubKey().Address()))
	s.Require().NotNil(account)
	tx, err := simtestutil.GenSignedMockTx(
		rand.New(rand.NewSource(1)), txConfig, []sdk.Msg{msg}, sdk.NewCoins(), 5_000_000,
		s.Setup.Ctx.ChainID(), []uint64{account.GetAccountNumber()}, []uint64{account.GetSequence()}, priv,
	)
	s.Require().NoError(err)
	_, _, err = s.Setup.App.SimDeliver(txConfig.TxEncoder(), tx)
	return err
}

func (s *IntegrationTestSuite) TestRoundOneBondFinisherRoundingShortStartsVoting() {
	fx := s.newReportedStake()
	quote := fx.stake
	remaining := math.NewInt(4)

	proposer := sample.AccAddressBytes()
	s.Setup.MintTokens(proposer, quote.Sub(remaining))
	dispute := s.proposeDispute(fx.report, disputetypes.Major, proposer, quote.Sub(remaining), false)
	s.Require().Equal(remaining, dispute.SlashAmount.Sub(dispute.FeeTotal))
	s.Require().Equal(disputetypes.Prevote, dispute.DisputeStatus)

	bondPriv := secp256k1.GenPrivKey()
	bondPayer := sdk.AccAddress(bondPriv.PubKey().Address())
	selectorStake := math.NewInt(2)
	s.delegate(bondPayer, fx.vals[1], selectorStake)
	s.registerSelfReporter(bondPayer)
	for i := 0; i < 2; i++ {
		selector := sample.AccAddressBytes()
		s.delegate(selector, fx.vals[1], selectorStake)
		s.Require().NoError(s.Setup.Reporterkeeper.Selectors.Set(
			s.Setup.Ctx,
			selector.Bytes(),
			reportertypes.NewSelection(bondPayer, 1),
		))
	}

	// With three equal selector balances, a nominal four-loya payment allocates
	// one loya to each selector. The backed amount is therefore three loya.
	probeCtx, _ := s.Setup.Ctx.CacheContext()
	backed, err := s.Setup.Reporterkeeper.FeeFromReporterStakeActual(
		probeCtx, bondPayer, remaining, dispute.HashId, true,
	)
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(3), backed)

	moduleBefore := s.moduleBalance()
	bondMsg := &disputetypes.MsgAddFeeToDispute{
		Creator:     bondPayer.String(),
		DisputeId:   dispute.DisputeId,
		Amount:      sdk.NewCoin(s.Setup.Denom, remaining),
		PayFromBond: true,
	}
	s.Require().NoError(s.deliverFundingTx(bondMsg, bondPriv))

	stored, err := s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, dispute.DisputeId)
	s.Require().NoError(err)
	rewritten := quote.Sub(remaining).Add(backed)
	s.Require().Equal(disputetypes.Voting, stored.DisputeStatus)
	s.Require().Equal(rewritten, stored.SlashAmount)
	s.Require().Equal(rewritten, stored.DisputeFee)
	s.Require().Equal(rewritten, stored.FeeTotal)
	s.Require().Equal(roundOneBurn(rewritten), stored.BurnAmount)
	s.Require().Equal(backed, s.payerInfo(dispute.DisputeId, bondPayer).Amount)
	s.Require().Equal(moduleBefore.Add(backed).Add(rewritten), s.moduleBalance())
	reporter, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, fx.reporter)
	s.Require().NoError(err)
	s.Require().True(reporter.Jailed)
}
