package integration_test

import (
	"math/rand"

	"github.com/tellor-io/layer/testutil/sample"
	disputetypes "github.com/tellor-io/layer/x/dispute/types"
	reportertypes "github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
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

func (s *IntegrationTestSuite) TestRoundOneBondFinisherRollbackAndCashRetry() {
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
	selectors := []sdk.AccAddress{bondPayer}
	for i := 0; i < 2; i++ {
		selector := sample.AccAddressBytes()
		s.delegate(selector, fx.vals[1], selectorStake)
		s.Require().NoError(s.Setup.Reporterkeeper.Selectors.Set(
			s.Setup.Ctx,
			selector.Bytes(),
			reportertypes.NewSelection(bondPayer, 1),
		))
		selectors = append(selectors, selector)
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
	selectorStakeBefore := make([]math.Int, len(selectors))
	for i, selector := range selectors {
		selectorStakeBefore[i] = s.stakeBalance(selector, fx.vals[1])
	}
	proposerRowBefore, err := s.Setup.Disputekeeper.DisputeFeePayer.Get(
		s.Setup.Ctx, collections.Join(dispute.DisputeId, proposer.Bytes()),
	)
	s.Require().NoError(err)
	s.Require().Equal(quote.Sub(remaining), proposerRowBefore.Amount)

	// The signed nominal finisher is actually short by one loya. SimDeliver
	// must discard the entire cached state from the failed handler.
	bondMsg := &disputetypes.MsgAddFeeToDispute{
		Creator:     bondPayer.String(),
		DisputeId:   dispute.DisputeId,
		Amount:      sdk.NewCoin(s.Setup.Denom, remaining),
		PayFromBond: true,
	}
	err = s.deliverFundingTx(bondMsg, bondPriv)
	s.Require().ErrorIs(err, disputetypes.ErrContributionBelowMinimum)
	s.Require().ErrorContains(err, "collected 3 loya, need 4")

	stored, err := s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, dispute.DisputeId)
	s.Require().NoError(err)
	s.Require().Equal(dispute.FeeTotal, stored.FeeTotal)
	s.Require().Equal(disputetypes.Prevote, stored.DisputeStatus)
	s.Require().Equal(moduleBefore, s.moduleBalance())
	s.Require().Equal(proposerRowBefore, s.payerInfo(dispute.DisputeId, proposer))
	_, err = s.Setup.Disputekeeper.DisputeFeePayer.Get(
		s.Setup.Ctx, collections.Join(dispute.DisputeId, bondPayer.Bytes()),
	)
	s.Require().ErrorIs(err, collections.ErrNotFound)
	_, err = s.Setup.Reporterkeeper.FeePaidFromStakeByPayer(s.Setup.Ctx, dispute.HashId, bondPayer)
	s.Require().ErrorIs(err, collections.ErrNotFound)
	_, err = s.Setup.Reporterkeeper.DisputedDelegationAmounts.Get(s.Setup.Ctx, dispute.HashId)
	s.Require().ErrorIs(err, collections.ErrNotFound)
	for i, selector := range selectors {
		s.Require().Equal(selectorStakeBefore[i], s.stakeBalance(selector, fx.vals[1]))
	}
	reporter, err := s.Setup.Reporterkeeper.Reporters.Get(s.Setup.Ctx, fx.reporter)
	s.Require().NoError(err)
	s.Require().False(reporter.Jailed)

	// A legitimate cash finisher can commit the exact remaining amount after
	// the rejected bonded transaction. It uses a distinct signed account.
	cashPriv := secp256k1.GenPrivKey()
	cashPayer := sdk.AccAddress(cashPriv.PubKey().Address())
	s.Setup.MintTokens(cashPayer, remaining)
	cashBalanceBefore := s.Setup.Bankkeeper.GetBalance(s.Setup.Ctx, cashPayer, s.Setup.Denom).Amount
	cashMsg := &disputetypes.MsgAddFeeToDispute{
		Creator:   cashPayer.String(),
		DisputeId: dispute.DisputeId,
		Amount:    sdk.NewCoin(s.Setup.Denom, remaining),
	}
	s.Require().NoError(s.deliverFundingTx(cashMsg, cashPriv))

	stored, err = s.Setup.Disputekeeper.Disputes.Get(s.Setup.Ctx, dispute.DisputeId)
	s.Require().NoError(err)
	s.Require().Equal(disputetypes.Voting, stored.DisputeStatus)
	s.Require().Equal(quote, stored.SlashAmount)
	s.Require().Equal(quote, stored.DisputeFee)
	s.Require().Equal(quote, stored.FeeTotal)
	s.Require().Equal(moduleBefore.Add(quote).Add(remaining), s.moduleBalance())
	cashBalanceAfter := s.Setup.Bankkeeper.GetBalance(s.Setup.Ctx, cashPayer, s.Setup.Denom).Amount
	s.Require().Equal(remaining, cashBalanceBefore.Sub(cashBalanceAfter))
	s.Require().Equal(remaining, s.payerInfo(dispute.DisputeId, cashPayer).Amount)
	_, err = s.Setup.Disputekeeper.DisputeFeePayer.Get(
		s.Setup.Ctx, collections.Join(dispute.DisputeId, bondPayer.Bytes()),
	)
	s.Require().ErrorIs(err, collections.ErrNotFound)
	for i, selector := range selectors {
		s.Require().Equal(selectorStakeBefore[i], s.stakeBalance(selector, fx.vals[1]))
	}
}
