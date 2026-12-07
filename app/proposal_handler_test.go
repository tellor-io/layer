package app_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	abcitypes "github.com/cometbft/cometbft/abci/types"
	cmtprotocrypto "github.com/cometbft/cometbft/proto/tendermint/crypto"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
	"github.com/tellor-io/layer/app"
	"github.com/tellor-io/layer/app/mocks"
	"github.com/tellor-io/layer/app/testutils"
	"github.com/tellor-io/layer/testutil/sample"
	"go.uber.org/mock/gomock"

	coreheader "cosmossdk.io/core/header"
	"cosmossdk.io/log"

	"github.com/cosmos/cosmos-sdk/baseapp"
	baseappmock "github.com/cosmos/cosmos-sdk/baseapp/testutil/mock"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

type ProposalHandlerTestSuite struct {
	suite.Suite
	ctx             sdk.Context
	proposalHandler *app.ProposalHandler
	oracleKeeper    *mocks.OracleKeeper
	bridgeKeeper    *mocks.BridgeKeeper
	stakingKeeper   *mocks.StakingKeeper
	valStore        *baseappmock.MockValidatorStore
}

func (s *ProposalHandlerTestSuite) SetupTest() {
	// require := s.Require()
	viper.Set("keyring-backend", "test")
	viper.Set("keyring-dir", os.TempDir())
	viper.Set("key-name", "my-key-name")

	registry := codectypes.NewInterfaceRegistry()
	cdc := codec.NewProtoCodec(registry)

	s.oracleKeeper = mocks.NewOracleKeeper(s.T())
	s.bridgeKeeper = mocks.NewBridgeKeeper(s.T())
	s.stakingKeeper = mocks.NewStakingKeeper(s.T())

	s.ctx = testutils.CreateTestContext(s.T())
	ctrl := gomock.NewController(s.T())
	s.valStore = baseappmock.NewMockValidatorStore(ctrl)
	s.proposalHandler = app.NewProposalHandler(
		log.NewNopLogger(),
		s.valStore,
		cdc,
		s.oracleKeeper,
		s.bridgeKeeper,
		s.stakingKeeper,
	)
}

func TestProposalHandlerTestSuite(t *testing.T) {
	suite.Run(t, new(ProposalHandlerTestSuite))
}

func (s *ProposalHandlerTestSuite) TestValidatorOperatorAddressFromVote() {
	require := s.Require()
	p := s.proposalHandler
	require.NotNil(p)
	sk := s.stakingKeeper
	require.NotNil(sk)
	ctx := s.ctx
	require.NotNil(ctx)

	valAddr := sample.AccAddressBytes()
	consAddr := sdk.ConsAddress(valAddr)
	vote := abcitypes.ExtendedVoteInfo{
		Validator: abcitypes.Validator{
			Address: consAddr,
		},
	}

	sk.On("GetValidatorByConsAddr", ctx, consAddr).Return(stakingtypes.Validator{
		OperatorAddress: valAddr.String(),
	}, nil)

	operatorAddr, err := p.ValidatorOperatorAddressFromVote(ctx, vote)
	require.NoError(err)
	require.Equal(valAddr.String(), operatorAddr)
}

func (s *ProposalHandlerTestSuite) TestCheckOracleAttestationsFromLastCommit() {
	require := s.Require()
	p := s.proposalHandler
	require.NotNil(p)
	sk := s.stakingKeeper
	require.NotNil(sk)
	ctx := s.ctx
	require.NotNil(ctx)

	commit, voteExt, _, valAddr, consAddr, _ := testutils.GenerateCommit(s.T(), ctx)
	sk.On("GetValidatorByConsAddr", ctx, consAddr).Return(stakingtypes.Validator{
		OperatorAddress: valAddr.String(),
	}, nil)

	att, snap, addrs := p.CheckOracleAttestationsFromLastCommit(ctx, commit)
	require.Equal(voteExt.OracleAttestations[0].Attestation, att[0])
	require.Equal(voteExt.OracleAttestations[0].Snapshot, snap[0])
	require.Equal(valAddr.String(), addrs[0])
}

func (s *ProposalHandlerTestSuite) TestSetEVMAddresses() {
	require := s.Require()
	p := s.proposalHandler
	require.NotNil(p)
	bk := s.bridgeKeeper
	require.NotNil(bk)
	ctx := s.ctx
	require.NotNil(ctx)

	operAddrs := []string{
		"0x1",
	}
	evmAddrs := []string{
		"0x1",
	}
	bk.On("SetEVMAddressByOperator", ctx, operAddrs[0], common.HexToAddress(evmAddrs[0]).Bytes()).Return(nil).Once()
	// bk.On("SetEVMAddressByOperator", ctx, operAddrs[1], common.HexToAddress(evmAddrs[1]).Bytes()).Return(nil).Once()
	// bk.On("SetEVMAddressByOpeator", ctx, operAddrs[2], common.HexToAddress(evmAddrs[2]).Bytes()).Return(nil).Once()
	require.NoError(p.SetEVMAddresses(ctx, operAddrs, evmAddrs))

	bk.On("SetEVMAddressByOperator", ctx, operAddrs[0], common.HexToAddress(evmAddrs[0]).Bytes()).Return(errors.New("error")).Once()
	require.NoError(p.SetEVMAddresses(ctx, operAddrs, evmAddrs))
}

func (s *ProposalHandlerTestSuite) TestCheckInitialSignaturesFromLastCommit() {
	require := s.Require()
	p := s.proposalHandler
	bk := s.bridgeKeeper
	sk := s.stakingKeeper
	require.NotNil(bk)
	require.NotNil(sk)
	ctx := s.ctx
	require.NotNil(ctx)

	// not BlockIDFlagCommit vote
	valAccAddr1 := sample.AccAddressBytes()
	consAddr := sdk.ConsAddress(valAccAddr1)
	val1 := abcitypes.Validator{
		Address: consAddr,
	}
	ext := abcitypes.ExtendedCommitInfo{}
	ext.Votes = []abcitypes.ExtendedVoteInfo{
		{
			Validator: val1,
		},
	}
	res1, res2 := p.CheckInitialSignaturesFromLastCommit(s.ctx, ext)
	require.Empty(res1)
	require.Empty(res2)

	// BlockIDFlagCommit vote
	commit, voteExt, addrsExpected, valAddr, consAddr, _ := testutils.GenerateCommit(s.T(), ctx)
	sk.On("GetValidatorByConsAddr", ctx, consAddr).Return(stakingtypes.Validator{
		OperatorAddress: valAddr.String(),
	}, nil)
	bk.On("EVMAddressFromSignatures", ctx, voteExt.InitialSignature.SignatureA, voteExt.InitialSignature.SignatureB, valAddr.String()).Return(addrsExpected, nil).Once()
	bk.On("GetEVMAddressByOperator", ctx, valAddr.String()).Return(nil, errors.New("error"))
	res1, res2 = p.CheckInitialSignaturesFromLastCommit(ctx, commit)
	require.Equal(valAddr.String(), res1[0])
	require.Equal(addrsExpected.String(), res2[0])

	bk.On("EVMAddressFromSignatures", ctx, voteExt.InitialSignature.SignatureA, voteExt.InitialSignature.SignatureB, valAddr.String()).Return(nil, errors.New("error")).Once()
	res1, res2 = p.CheckInitialSignaturesFromLastCommit(ctx, commit)
	require.Empty(res1)
	require.Empty(res2)
}

func (s *ProposalHandlerTestSuite) TestCheckValsetSignaturesFromLastCommit() {
	require := s.Require()
	p := s.proposalHandler
	bk := s.bridgeKeeper
	sk := s.stakingKeeper
	require.NotNil(bk)
	require.NotNil(sk)
	ctx := s.ctx
	require.NotNil(ctx)

	commit, voteExt, _, valAddr, consAddr, _ := testutils.GenerateCommit(s.T(), ctx)
	sk.On("GetValidatorByConsAddr", ctx, consAddr).Return(stakingtypes.Validator{
		OperatorAddress: valAddr.String(),
	}, nil)

	operAddrs, timestamps, signatures := p.CheckValsetSignaturesFromLastCommit(ctx, commit)
	require.Equal(valAddr.String(), operAddrs[0])
	require.Equal(uint64(timestamps[0]), voteExt.ValsetSignature.Timestamp)
	require.Equal(signatures[0], hex.EncodeToString(voteExt.ValsetSignature.Signature))
}

// func (s *ProposalHandlerTestSuite) TestPrepareProposalHandler() ([][]byte, sdk.AccAddress) {
// 	require := s.Require()
// 	p := s.proposalHandler
// 	bk := s.bridgeKeeper
// 	sk := s.stakingKeeper
// 	ctx := s.ctx
// 	require.NotNil(p)
// 	require.NotNil(bk)
// 	require.NotNil(sk)
// 	require.NotNil(ctx)

// 	extCommit, voteExt, evmAddr, accAddr, consAddr, _ := testutils.GenerateCommit(s.T(), ctx)

// 	// Set up mock expectations with gomock matchers
// 	s.valStore.EXPECT().GetPubKeyByConsAddr(gomock.Any(), consAddr).Return(cmtprotocrypto.PublicKey{}, nil).AnyTimes()
// 	bk.On("EVMAddressFromSignatures", ctx, voteExt.InitialSignature.SignatureA, voteExt.InitialSignature.SignatureB, consAddr.String()).Return(evmAddr, nil)
// 	bk.On("GetEVMAddressByOperator", ctx, accAddr.String()).Return(nil, errors.New("error"))

// 	lastCommit := abcitypes.CommitInfo{
// 		Round: 2,
// 		Votes: []abcitypes.VoteInfo{
// 			{
// 				Validator: abcitypes.Validator{
// 					Address: accAddr.Bytes(),
// 					Power:   1000,
// 				},
// 			},
// 		},
// 	}
// 	cometInfo := baseapp.NewBlockInfo(
// 		nil,
// 		nil,
// 		nil,
// 		lastCommit,
// 	)

// 	ctx = ctx.WithBlockHeight(3)
// 	ctx = ctx.WithCometInfo(cometInfo)
// 	ctx = ctx.WithHeaderInfo(coreheader.Info{
// 		Height: 3,
// 	})

// 	req := abcitypes.RequestPrepareProposal{
// 		Height:          3,
// 		LocalLastCommit: extCommit,
// 	}

// 	res, err := p.PrepareProposalHandler(ctx, &req)
// 	require.NoError(err)
// 	require.NotNil(res)

// 	return res.Txs, accAddr
// }

func (s *ProposalHandlerTestSuite) TestProcessProposalHandler() {
	require := s.Require()
	p := s.proposalHandler
	require.NotNil(p)
	ctx := s.ctx
	require.NotNil(ctx)
	bk := s.bridgeKeeper
	require.NotNil(bk)
	sk := s.stakingKeeper
	require.NotNil(sk)

	pubKey, privKey, consAddr, _ := testutils.GenerateProposer(s.T())
	sigA, sigB, evmAddr := testutils.GenerateSignatures(s.T())
	sk.On("GetParams", mock.Anything).Return(stakingtypes.Params{
		MaxValidators: 100,
	}, nil)

	ve := app.BridgeVoteExtension{
		OracleAttestations: []app.OracleAttestation{
			{
				Attestation: []byte("attestation"),
				Snapshot:    []byte("snapshot"),
			},
		},
		InitialSignature: app.InitialSignature{
			SignatureA: sigA,
			SignatureB: sigB,
		},
		ValsetSignature: app.BridgeValsetSignature{
			Signature: []byte("valSetSignature"),
			Timestamp: uint64(ctx.BlockTime().Unix()),
		},
	}
	veBz, err := json.Marshal(ve)
	require.NoError(err)

	_, _, sig, err := testutils.SignCVE(veBz, 2, 2, privKey)
	require.NoError(err)

	localLastCommit := abcitypes.ExtendedCommitInfo{
		Votes: []abcitypes.ExtendedVoteInfo{
			{
				Validator: abcitypes.Validator{
					Address: consAddr.Bytes(),
					Power:   1000000000000,
				},
				VoteExtension:      veBz,
				BlockIdFlag:        cmtproto.BlockIDFlagCommit,
				ExtensionSignature: sig,
			},
		},
		Round: 2,
	}

	opAndEVMAddrs := app.OperatorAndEVM{
		OperatorAddresses: []string{consAddr.String()},
		EVMAddresses:      []string{evmAddr.String()},
	}
	valsetSigs := app.ValsetSignatures{
		OperatorAddresses: []string{consAddr.String()},
		Timestamps:        []int64{int64(ve.ValsetSignature.Timestamp)},
		Signatures:        []string{hex.EncodeToString(ve.ValsetSignature.Signature)},
	}
	oracleAttestations := app.OracleAttestations{
		OperatorAddresses: []string{consAddr.String()},
		Attestations:      [][]byte{ve.OracleAttestations[0].Attestation},
		Snapshots:         [][]byte{ve.OracleAttestations[0].Snapshot},
	}

	injectedVoteExtTx := app.VoteExtTx{
		BlockHeight:        int64(2),
		OpAndEVMAddrs:      opAndEVMAddrs,
		ValsetSigs:         valsetSigs,
		OracleAttestations: oracleAttestations,
		ExtendedCommitInfo: localLastCommit,
	}
	injBz, err := json.Marshal(injectedVoteExtTx)
	require.NoError(err)

	lastCommit := abcitypes.CommitInfo{
		Round: 2,
		Votes: []abcitypes.VoteInfo{
			{
				Validator: abcitypes.Validator{
					Address: consAddr.Bytes(),
					Power:   1000000000000,
				},
				BlockIdFlag: cmtproto.BlockIDFlagCommit,
			},
		},
	}
	cometInfo := baseapp.NewBlockInfo(
		nil,
		nil,
		nil,
		lastCommit,
	)

	ctx = ctx.WithBlockHeight(3)
	ctx = ctx.WithCometInfo(cometInfo)
	ctx = ctx.WithHeaderInfo(coreheader.Info{
		Height:  3,
		ChainID: "layer",
	})

	req := abcitypes.RequestProcessProposal{
		Txs:                [][]byte{injBz},
		Height:             3,
		ProposedLastCommit: lastCommit,
	}

	validPubKey := cmtprotocrypto.PublicKey{
		Sum: &cmtprotocrypto.PublicKey_Ed25519{
			Ed25519: pubKey,
		},
	}
	s.valStore.EXPECT().GetPubKeyByConsAddr(ctx, consAddr).Return(validPubKey, nil).AnyTimes()

	bk.On("EVMAddressFromSignatures", ctx, sigA, sigB, consAddr.String()).Return(evmAddr, nil)
	bk.On("GetEVMAddressByOperator", ctx, consAddr.String()).Return(nil, errors.New("error"))
	sk.On("GetValidatorByConsAddr", ctx, consAddr).Return(stakingtypes.Validator{
		OperatorAddress: consAddr.String(),
	}, nil)
	res, err := p.ProcessProposalHandler(ctx, &req)
	require.NoError(err)
	require.NotNil(res)
}

// prepareFixture wires mocks and returns a ctx + ExtendedCommitInfo suitable
// for calling PrepareProposalHandler at height 3 (VE enabled at height 1).
func (s *ProposalHandlerTestSuite) prepareFixture() (sdk.Context, abcitypes.ExtendedCommitInfo) {
	return s.prepareFixtureWithAttestation([]byte("attestation"))
}

// prepareFixtureWithAttestation is prepareFixture with a chosen attestation, so a test can make the vote extension tx large.
func (s *ProposalHandlerTestSuite) prepareFixtureWithAttestation(attestation []byte) (sdk.Context, abcitypes.ExtendedCommitInfo) {
	require := s.Require()
	bk := s.bridgeKeeper
	sk := s.stakingKeeper

	pubKey, privKey, consAddr, _ := testutils.GenerateProposer(s.T())
	sigA, sigB, evmAddr := testutils.GenerateSignatures(s.T())

	sk.On("GetParams", mock.Anything).Return(stakingtypes.Params{
		MaxValidators: 100,
	}, nil)

	ve := app.BridgeVoteExtension{
		OracleAttestations: []app.OracleAttestation{
			{
				Attestation: attestation,
				Snapshot:    []byte("snapshot"),
			},
		},
		InitialSignature: app.InitialSignature{
			SignatureA: sigA,
			SignatureB: sigB,
		},
		ValsetSignature: app.BridgeValsetSignature{
			Signature: []byte("valSetSignature"),
			Timestamp: uint64(s.ctx.BlockTime().Unix()),
		},
	}
	veBz, err := json.Marshal(ve)
	require.NoError(err)

	_, _, sig, err := testutils.SignCVE(veBz, 2, 2, privKey)
	require.NoError(err)

	localLastCommit := abcitypes.ExtendedCommitInfo{
		Votes: []abcitypes.ExtendedVoteInfo{
			{
				Validator: abcitypes.Validator{
					Address: consAddr.Bytes(),
					Power:   1000000000000,
				},
				VoteExtension:      veBz,
				BlockIdFlag:        cmtproto.BlockIDFlagCommit,
				ExtensionSignature: sig,
			},
		},
		Round: 2,
	}

	lastCommit := abcitypes.CommitInfo{
		Round: 2,
		Votes: []abcitypes.VoteInfo{
			{
				Validator: abcitypes.Validator{
					Address: consAddr.Bytes(),
					Power:   1000000000000,
				},
				BlockIdFlag: cmtproto.BlockIDFlagCommit,
			},
		},
	}

	ctx := s.ctx.WithBlockHeight(3)
	ctx = ctx.WithCometInfo(baseapp.NewBlockInfo(nil, nil, nil, lastCommit))
	ctx = ctx.WithHeaderInfo(coreheader.Info{
		Height:  3,
		ChainID: "layer",
	})

	validPubKey := cmtprotocrypto.PublicKey{
		Sum: &cmtprotocrypto.PublicKey_Ed25519{
			Ed25519: pubKey,
		},
	}
	s.valStore.EXPECT().GetPubKeyByConsAddr(gomock.Any(), gomock.Any()).Return(validPubKey, nil).AnyTimes()

	bk.On("EVMAddressFromSignatures", ctx, sigA, sigB, consAddr.String()).Return(evmAddr, nil)
	bk.On("GetEVMAddressByOperator", ctx, consAddr.String()).Return(nil, errors.New("error"))
	sk.On("GetValidatorByConsAddr", ctx, consAddr).Return(stakingtypes.Validator{
		OperatorAddress: consAddr.String(),
	}, nil)

	return ctx, localLastCommit
}

// handlerWithLog returns a proposal handler that writes its log lines to the returned buffer.
func (s *ProposalHandlerTestSuite) handlerWithLog() (*app.ProposalHandler, *bytes.Buffer) {
	logs := &bytes.Buffer{}
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	handler := app.NewProposalHandler(log.NewLogger(logs, log.ColorOption(false)), s.valStore, cdc, s.oracleKeeper, s.bridgeKeeper, s.stakingKeeper)
	return handler, logs
}

// veTxBlockSize runs the handler with plenty of room and returns how many bytes CometBFT counts for the vote extension tx.
func (s *ProposalHandlerTestSuite) veTxBlockSize(handler *app.ProposalHandler, ctx sdk.Context, localLastCommit abcitypes.ExtendedCommitInfo) int64 {
	res, err := handler.PrepareProposalHandler(ctx, &abcitypes.RequestPrepareProposal{
		Height:          3,
		MaxTxBytes:      100_000_000,
		LocalLastCommit: localLastCommit,
	})
	s.Require().NoError(err)
	s.Require().Len(res.Txs, 1)
	return cmttypes.ComputeProtoSizeForTxs([]cmttypes.Tx{res.Txs[0]})
}

// TestPrepareProposalTrimsFullMempool is the full-mempool chain-halt regression:
// reaped tx bytes exceed MaxTxBytes, so the proposal must be trimmed and stay
// inside CometBFT's own size limit.
func (s *ProposalHandlerTestSuite) TestPrepareProposalTrimsFullMempool() {
	require := s.Require()

	ctx, localLastCommit := s.prepareFixture()

	fatTxs := make([][]byte, 20) // 20 × 900 B = 18 KB > 10 KB budget
	for i := range fatTxs {
		fatTxs[i] = make([]byte, 900)
	}

	req := abcitypes.RequestPrepareProposal{
		Txs:             fatTxs,
		Height:          3,
		MaxTxBytes:      10_000,
		LocalLastCommit: localLastCommit,
	}

	res, err := s.proposalHandler.PrepareProposalHandler(ctx, &req)
	require.NoError(err)
	require.NotNil(res)

	// Trimmed, and VE tx kept first.
	require.Greater(len(res.Txs), 1)
	require.Less(len(res.Txs), len(fatTxs)+1)
	var veTx app.VoteExtTx
	require.NoError(json.Unmarshal(res.Txs[0], &veTx))

	// The result must pass the same size check CometBFT runs on a proposal.
	require.NoError(cmttypes.ToTxs(res.Txs).Validate(req.MaxTxBytes))

	// Kept txs are an unmodified prefix of the reaped txs (no reordering).
	for i, tx := range res.Txs[1:] {
		require.Equal(fatTxs[i], tx)
	}
}

// A vote extension tx of 2 MiB or more costs one more byte in a block than a smaller tx does.
func (s *ProposalHandlerTestSuite) TestPrepareProposalLargeVETxStaysWithinLimit() {
	require := s.Require()

	ctx, localLastCommit := s.prepareFixtureWithAttestation(make([]byte, 800_000))

	// Run once with plenty of room to learn how big the vote extension tx is.
	res, err := s.proposalHandler.PrepareProposalHandler(ctx, &abcitypes.RequestPrepareProposal{
		Height:          3,
		MaxTxBytes:      100_000_000,
		LocalLastCommit: localLastCommit,
	})
	require.NoError(err)
	require.Len(res.Txs, 1)
	require.GreaterOrEqual(len(res.Txs[0]), 2<<20)
	veSize := cmttypes.ComputeProtoSizeForTxs([]cmttypes.Tx{res.Txs[0]})

	// Each of these txs is big enough that CometBFT counts exactly 4 extra bytes for it.
	txs := [][]byte{make([]byte, 20_000), make([]byte, 20_000), make([]byte, 20_000)}
	txsSize := cmttypes.ComputeProtoSizeForTxs(cmttypes.ToTxs(txs))

	// With exactly enough room, every tx is kept.
	req := abcitypes.RequestPrepareProposal{
		Txs:             txs,
		Height:          3,
		MaxTxBytes:      veSize + txsSize,
		LocalLastCommit: localLastCommit,
	}
	res, err = s.proposalHandler.PrepareProposalHandler(ctx, &req)
	require.NoError(err)
	require.Len(res.Txs, 4)
	require.NoError(cmttypes.ToTxs(res.Txs).Validate(req.MaxTxBytes))

	// One byte short, the last tx is dropped so the block still fits.
	req.MaxTxBytes = veSize + txsSize - 1
	res, err = s.proposalHandler.PrepareProposalHandler(ctx, &req)
	require.NoError(err)
	require.Len(res.Txs, 3)
	require.NoError(cmttypes.ToTxs(res.Txs).Validate(req.MaxTxBytes))
}

// When the vote extension tx fits the block exactly, the proposal is valid and nothing is logged as too big.
func (s *ProposalHandlerTestSuite) TestPrepareProposalVETxExactFit() {
	require := s.Require()

	ctx, localLastCommit := s.prepareFixture()
	handler, logs := s.handlerWithLog()
	veSize := s.veTxBlockSize(handler, ctx, localLastCommit)

	// There is room for the vote extension tx only, so the waiting tx is left for the next block.
	req := abcitypes.RequestPrepareProposal{
		Txs:             [][]byte{make([]byte, 900)},
		Height:          3,
		MaxTxBytes:      veSize,
		LocalLastCommit: localLastCommit,
	}
	res, err := handler.PrepareProposalHandler(ctx, &req)
	require.NoError(err)
	require.Len(res.Txs, 1)
	require.NoError(cmttypes.ToTxs(res.Txs).Validate(req.MaxTxBytes))
	require.NotContains(logs.String(), "exceeds MaxTxBytes")
}

// Known limitation, to be fixed in a follow-up: a vote extension tx bigger than the block is still returned, and CometBFT rejects it.
func (s *ProposalHandlerTestSuite) TestPrepareProposalKeepsVEWhenBudgetTooSmall() {
	require := s.Require()

	ctx, localLastCommit := s.prepareFixture()
	handler, logs := s.handlerWithLog()
	veSize := s.veTxBlockSize(handler, ctx, localLastCommit)

	// The block is one byte too small for the vote extension tx.
	req := abcitypes.RequestPrepareProposal{
		Txs:             [][]byte{make([]byte, 900)},
		Height:          3,
		MaxTxBytes:      veSize - 1,
		LocalLastCommit: localLastCommit,
	}
	res, err := handler.PrepareProposalHandler(ctx, &req)
	require.NoError(err)
	require.Len(res.Txs, 1)
	var veTx app.VoteExtTx
	require.NoError(json.Unmarshal(res.Txs[0], &veTx))

	// CometBFT's own size check refuses this proposal, which is what stops the proposer.
	require.Error(cmttypes.ToTxs(res.Txs).Validate(req.MaxTxBytes))
	// The log gives the size the way CometBFT counts it.
	require.Contains(logs.String(), "exceeds MaxTxBytes")
	require.Contains(logs.String(), fmt.Sprintf("ve_size=%d", veSize))
}

func (s *ProposalHandlerTestSuite) TestProcessProposalHandler_EmptyTxs() {
	require := s.Require()
	p := s.proposalHandler
	ctx := s.ctx

	ctx = ctx.WithBlockHeight(3)

	// Empty Txs after vote extensions enabled should reject, not panic
	req := abcitypes.RequestProcessProposal{
		Txs:    [][]byte{},
		Height: 3,
	}

	res, err := p.ProcessProposalHandler(ctx, &req)
	require.NoError(err)
	require.NotNil(res)
	require.Equal(abcitypes.ResponseProcessProposal_REJECT, res.Status)
}

func (s *ProposalHandlerTestSuite) TestPreBlocker() {
	require := s.Require()
	p := s.proposalHandler
	bk := s.bridgeKeeper
	sk := s.stakingKeeper
	require.NotNil(bk)
	require.NotNil(sk)
	ctx := s.ctx
	require.NotNil(ctx)

	_, privKey, consAddr, _ := testutils.GenerateProposer(s.T())
	sigA, sigB, evmAddr := testutils.GenerateSignatures(s.T())

	ve := app.BridgeVoteExtension{
		OracleAttestations: []app.OracleAttestation{
			{
				Attestation: []byte("attestation"),
				Snapshot:    []byte("snapshot"),
			},
		},
		InitialSignature: app.InitialSignature{
			SignatureA: sigA,
			SignatureB: sigB,
		},
		ValsetSignature: app.BridgeValsetSignature{
			Signature: []byte("valSetSignature"),
			Timestamp: uint64(ctx.BlockTime().Unix()),
		},
	}
	veBz, err := json.Marshal(ve)
	require.NoError(err)

	_, _, sig, err := testutils.SignCVE(veBz, 2, 2, privKey)
	require.NoError(err)

	localLastCommit := abcitypes.ExtendedCommitInfo{
		Votes: []abcitypes.ExtendedVoteInfo{
			{
				Validator: abcitypes.Validator{
					Address: consAddr.Bytes(),
					Power:   1000000000000,
				},
				VoteExtension:      veBz,
				BlockIdFlag:        cmtproto.BlockIDFlagCommit,
				ExtensionSignature: sig,
			},
		},
		Round: 2,
	}

	opAndEVMAddrs := app.OperatorAndEVM{
		OperatorAddresses: []string{consAddr.String()},
		EVMAddresses:      []string{evmAddr.String()},
	}
	valsetSigs := app.ValsetSignatures{
		OperatorAddresses: []string{consAddr.String()},
		Timestamps:        []int64{int64(ve.ValsetSignature.Timestamp)},
		Signatures:        []string{hex.EncodeToString(ve.ValsetSignature.Signature)},
	}
	oracleAttestations := app.OracleAttestations{
		OperatorAddresses: []string{consAddr.String()},
		Attestations:      [][]byte{ve.OracleAttestations[0].Attestation},
		Snapshots:         [][]byte{ve.OracleAttestations[0].Snapshot},
	}

	injectedVoteExtTx := app.VoteExtTx{
		BlockHeight:        int64(2),
		OpAndEVMAddrs:      opAndEVMAddrs,
		ValsetSigs:         valsetSigs,
		OracleAttestations: oracleAttestations,
		ExtendedCommitInfo: localLastCommit,
	}
	injBz, err := json.Marshal(injectedVoteExtTx)
	require.NoError(err)

	req := abcitypes.RequestFinalizeBlock{
		Txs:    [][]byte{injBz},
		Height: 3,
	}

	ctx = ctx.WithBlockHeight(3)

	var veTx app.VoteExtTx
	err = json.Unmarshal(injBz, &veTx)
	require.NoError(err)

	bk.On("EVMAddressFromSignatures", ctx, sigA, sigB, consAddr.String()).Return(evmAddr, nil)
	sk.On("GetValidatorByConsAddr", ctx, consAddr).Return(stakingtypes.Validator{
		OperatorAddress: consAddr.String(),
	}, nil)
	bk.On("SetEVMAddressByOperator", ctx, consAddr.String(), evmAddr.Bytes()).Return(nil)
	bk.On("SetBridgeValsetSignature", ctx, consAddr.String(), ve.ValsetSignature.Timestamp, veTx.ValsetSigs.Signatures[0]).Return(nil)
	bk.On("SetOracleAttestation", ctx, consAddr.String(), ve.OracleAttestations[0].Snapshot, ve.OracleAttestations[0].Attestation).Return(nil)

	res, err := p.PreBlocker(ctx, &req)
	require.NoError(err)
	require.NotNil(res)
}
