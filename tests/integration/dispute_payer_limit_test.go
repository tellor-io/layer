package integration_test

import (
	v620 "github.com/tellor-io/layer/app/upgrades/v6.2.0"
	"github.com/tellor-io/layer/testutil/sample"
	layertypes "github.com/tellor-io/layer/types"
	"github.com/tellor-io/layer/x/dispute/keeper"
	"github.com/tellor-io/layer/x/dispute/types"
	reportertypes "github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/math"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
)

func (s *IntegrationTestSuite) TestPayerLimitFixedAtOpening() {
	fx := s.newReportedStake()
	ctx := s.Setup.Ctx
	k := s.Setup.Disputekeeper
	server := keeper.NewMsgServerImpl(k)
	gov := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	update := func(authority string, limit uint64) error {
		msg := &types.MsgUpdateMaxRoundOnePayers{Authority: authority, MaxRoundOnePayers: limit}
		route := s.Setup.App.MsgServiceRouter().Handler(msg)
		s.Require().NotNil(route)
		_, err := route(ctx, msg)
		return err
	}
	params, err := k.Params.Get(ctx)
	s.Require().NoError(err)
	s.Equal(uint64(100), params.MaxRoundOnePayers)
	s.ErrorIs(update(sample.AccAddressBytes().String(), 3), govtypes.ErrInvalidSigner)
	s.Error(update(gov, 0))
	s.Error(update(gov, 1))
	unchanged, err := k.Params.Get(ctx)
	s.Require().NoError(err)
	s.Equal(params, unchanged)
	// Submission checks the protobuf signer and the governance message route.
	msg := &types.MsgUpdateMaxRoundOnePayers{Authority: gov, MaxRoundOnePayers: 3}
	proposal, err := s.Setup.Govkeeper.SubmitProposal(ctx, []sdk.Msg{msg}, "", "Set payer limit", "Set the limit to three", sample.AccAddressBytes(), false)
	s.Require().NoError(err)
	messages, err := proposal.GetMsgs()
	s.Require().NoError(err)
	s.Require().Len(messages, 1)
	_, err = s.Setup.App.MsgServiceRouter().Handler(messages[0])(ctx, messages[0])
	s.Require().NoError(err)

	proposer := sample.AccAddressBytes()
	s.Setup.MintTokens(proposer, layertypes.OnePercent.MulRaw(2))
	first := s.proposeDispute(fx.report, types.Major, proposer, layertypes.OnePercent, false)
	s.Require().Equal(uint64(3), first.MaxRoundOnePayers)
	s.Require().NoError(update(gov, 2))
	second := s.proposeDispute(fx.report, types.Minor, proposer, layertypes.OnePercent, false)
	s.Require().Equal(uint64(2), second.MaxRoundOnePayers)
	add := func(d types.Dispute, amount math.Int) (sdk.AccAddress, error) {
		payer := sample.AccAddressBytes()
		s.Setup.MintTokens(payer, amount)
		_, err := server.AddFeeToDispute(ctx, &types.MsgAddFeeToDispute{Creator: payer.String(), DisputeId: d.DisputeId, Amount: sdk.NewCoin(s.Setup.Denom, amount)})
		return payer, err
	}

	// At limit two the proposer and a distinct exact finisher fill both slots.
	_, err = add(second, second.SlashAmount.Sub(second.FeeTotal).SubRaw(1))
	s.Require().Error(err)
	// The older dispute still admits one new partial payer at half the quote.
	half := first.SlashAmount.QuoRaw(2)
	middle, err := add(first, half)
	s.Require().NoError(err)
	remainder := first.SlashAmount.Sub(first.FeeTotal).Sub(half)
	_, err = add(first, remainder.SubRaw(1))
	s.Require().Error(err)
	finisher, err := add(first, remainder)
	s.Require().NoError(err)
	for _, payer := range []sdk.AccAddress{proposer, middle, finisher} {
		s.True(s.payerInfo(first.DisputeId, payer).Amount.IsPositive())
	}
	stored, err := k.Disputes.Get(ctx, first.DisputeId)
	s.Require().NoError(err)
	s.Equal(types.Voting, stored.DisputeStatus)
	s.Equal(first.MaxRoundOnePayers, stored.MaxRoundOnePayers)
}

func (s *IntegrationTestSuite) TestLegacyPayerLimitMigration() {
	fx := s.newReportedStake()
	ctx := s.Setup.Ctx
	k := s.Setup.Disputekeeper
	payer := sample.AccAddressBytes()
	s.Setup.MintTokens(payer, layertypes.OnePercent)
	d := s.proposeDispute(fx.report, types.Major, payer, layertypes.OnePercent, false)
	// Previous encodings have no max_round_one_payers field in either record.
	d.MaxRoundOnePayers = 0
	s.Require().NoError(k.Disputes.Set(ctx, d.DisputeId, d))
	team := sample.AccAddressBytes().Bytes()
	s.Require().NoError(k.Params.Set(ctx, types.Params{TeamAddress: team}))

	mm := s.Setup.App.ModuleManager
	handler := v620.CreateUpgradeHandler(mm, s.Setup.App.Configurator(), k)
	plan := upgradetypes.Plan{Name: v620.UpgradeName}
	vm := mm.GetVersionMap()
	s.Require().Equal(uint64(1), vm[types.ModuleName])
	updated, err := handler(ctx, plan, vm)
	s.Require().NoError(err)
	s.Require().Equal(uint64(1), updated[types.ModuleName])
	params, err := k.Params.Get(ctx)
	s.Require().NoError(err)
	s.Equal(team, params.TeamAddress)
	s.Equal(uint64(100), params.MaxRoundOnePayers)

	params.MaxRoundOnePayers = 7
	s.Require().NoError(k.Params.Set(ctx, params))
	_, err = handler(ctx, plan, updated)
	s.Require().NoError(err)
	params, err = k.Params.Get(ctx)
	s.Require().NoError(err)
	s.Equal(team, params.TeamAddress)
	s.Equal(uint64(7), params.MaxRoundOnePayers)

	// Legacy disputes accept small partial top-ups and credit the coins that
	// actually unbonded when staking rounds down the tokens collected. A
	// later from-bond fill of the remaining quote can still start voting.
	newcomer := sample.AccAddressBytes()
	selector := sample.AccAddressBytes()
	s.delegate(newcomer, fx.vals[1], math.NewInt(2))
	s.registerSelfReporter(newcomer)
	s.delegate(selector, fx.vals[1], math.NewInt(2))
	s.Require().NoError(s.Setup.Reporterkeeper.Selectors.Set(ctx, selector, reportertypes.NewSelection(newcomer, 1)))
	_, err = keeper.NewMsgServerImpl(k).AddFeeToDispute(ctx, &types.MsgAddFeeToDispute{
		Creator: newcomer.String(), DisputeId: d.DisputeId, Amount: sdk.NewCoin(s.Setup.Denom, math.NewInt(3)), PayFromBond: true,
	})
	s.Require().NoError(err)
	receipt, err := s.Setup.Reporterkeeper.FeePaidFromStakeByPayer(ctx, d.HashId, newcomer)
	s.Require().NoError(err)
	s.Equal(math.NewInt(2), receipt.Total)
	stored, err := k.Disputes.Get(ctx, d.DisputeId)
	s.Require().NoError(err)
	s.Zero(stored.MaxRoundOnePayers)
	s.Equal(d.FeeTotal.Add(receipt.Total), stored.FeeTotal)
	s.Equal(receipt.Total, s.payerInfo(d.DisputeId, newcomer).Amount)
}
