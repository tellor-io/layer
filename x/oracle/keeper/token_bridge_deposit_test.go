package keeper_test

import (
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/stretchr/testify/mock"
	"github.com/tellor-io/layer/testutil/sample"
	"github.com/tellor-io/layer/utils"
	"github.com/tellor-io/layer/x/oracle/types"
	registrytypes "github.com/tellor-io/layer/x/registry/types"
	reportertypes "github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
)

func (s *KeeperTestSuite) TestGetTokenBridgeDeposit() {
	require := s.Require()
	k := s.oracleKeeper
	// regK := s.registryKeeper
	ctx := s.ctx

	err := k.QueryDataLimit.Set(s.ctx, types.QueryDataLimit{Limit: types.InitialQueryDataLimit()})
	require.NoError(err)
	// try trb/usd spot price, should err with NotTokenDeposit
	queryBytes, err := utils.QueryBytesFromString(queryData)
	require.NoError(err)
	res, err := k.PreventBridgeWithdrawalReport(ctx, queryBytes)
	require.NoError(err)
	require.False(res, "should not be a token deposit")

	// build TRBBridge queryData with method from x/bridge/withdraw_tokens.go
	queryTypeString := "TRBBridgeV2"
	toLayerBool := true
	withdrawalId := uint64(1)
	withdrawalIdUint64 := new(big.Int).SetUint64(withdrawalId)
	// prepare encoding
	StringType, err := abi.NewType("string", "", nil)
	require.NoError(err)
	Uint256Type, err := abi.NewType("uint256", "", nil)
	require.NoError(err)
	BoolType, err := abi.NewType("bool", "", nil)
	require.NoError(err)
	BytesType, err := abi.NewType("bytes", "", nil)
	require.NoError(err)
	// encode query data arguments first
	queryDataArgs := abi.Arguments{
		{Type: BoolType},
		{Type: Uint256Type},
	}
	queryDataArgsEncoded, err := queryDataArgs.Pack(toLayerBool, withdrawalIdUint64)
	require.NoError(err)
	// encode query data
	finalArgs := abi.Arguments{
		{Type: StringType},
		{Type: BytesType},
	}
	queryDataEncoded, err := finalArgs.Pack(queryTypeString, queryDataArgsEncoded)
	require.NoError(err)

	resp, err := k.TokenBridgeDepositQuery(ctx, queryDataEncoded)

	require.NoError(err)
	require.Equal(resp.QueryType, "TRBBridgeV2")
	require.Equal(resp.Amount, math.NewInt(0))
	require.Equal(resp.Expiration, uint64(2000))
	require.Equal(resp.RegistrySpecBlockWindow, uint64(2000))

	// try TRBBridge but toLayer is false
	toLayerBool = false
	withdrawalIdUint64 = new(big.Int).SetUint64(2)
	queryDataArgsEncoded, err = queryDataArgs.Pack(toLayerBool, withdrawalIdUint64)
	require.NoError(err)
	queryDataEncoded, err = finalArgs.Pack(queryTypeString, queryDataArgsEncoded)
	require.NoError(err)
	res, err = k.PreventBridgeWithdrawalReport(ctx, queryDataEncoded)
	require.ErrorContains(err, "cannot report token bridge withdrawal")
	require.False(res)
}

// func (s *KeeperTestSuite) TestHandleBridgeDepositCommit() {
// 	require := s.Require()
// 	k := s.oracleKeeper
// 	ctx := s.ctx
// 	ctx = ctx.WithBlockHeight(10)
// 	queryId, _ := utils.QueryIDFromDataString("0x5c13cd9c97dbb98f2429c101a2a8150e6c7a0ddaff6124ee176a3a411067ded0")

// 	queryMeta := types.QueryMeta{
// 		Id:                    1,
// 		Amount:                math.NewInt(100 * 1e6),
// 		Expiration:            10 + 10,
// 		RegistrySpecBlockWindow: 10,
// 		HasRevealedReports:    false,
// 		QueryData:             []byte("0x5c13cd9c97dbb98f2429c101a2a8150e6c7a0ddaff6124ee176a3a411067ded0"),
// 		QueryType:             "TRBBridge",
// 	}

// 	testCases := []struct {
// 		name      string
// 		setup     func()
// 		queryMeta types.QueryMeta
// 		queryId   []byte
// 		err       bool
// 		checks    func()
// 	}{
// 		{
// 			name:      "tipped and window not expired",
// 			queryMeta: queryMeta,
// 			err:       false,
// 		},
// 		{
// 			name: "tipped and window expired before offset",
// 			queryMeta: types.QueryMeta{
// 				Id:                    2,
// 				Amount:                math.NewInt(100 * 1e6),
// 				Expiration:            5,
// 				RegistrySpecBlockWindow: 10,
// 				HasRevealedReports:    false,
// 				QueryData:             []byte("0x5c13cd9c97dbb98f2429c101a2a8150e6c7a0ddaff6124ee176a3a411067ded0"),
// 				QueryType:             "TRBBridge",
// 			},
// 			err: false,
// 			checks: func() {
// 				query, err := k.Query.Get(ctx, collections.Join(queryId, uint64(2)))
// 				require.NoError(err)
// 				require.Equal(query.Expiration, ctx.BlockHeight() + int64(queryMeta.RegistrySpecBlockWindow))
// 			},
// 		},
// 		{
// 			name: "no tip and expired before blocktime",
// 			queryMeta: types.QueryMeta{
// 				Id:                    3,
// 				Amount:                math.NewInt(0),
// 				Expiration:            5,
// 				RegistrySpecBlockWindow: 2,
// 				HasRevealedReports:    false,
// 				QueryData:             []byte("0x5c13cd9c97dbb98f2429c101a2a8150e6c7a0ddaff6124ee176a3a411067ded0"),
// 				QueryType:             "TRBBridge",
// 			},
// 			err: false,
// 			checks: func() {
// 				query, err := k.Query.Get(ctx, collections.Join(queryId, uint64(0)))
// 				require.NoError(err)
// 				require.Equal(query.Expiration, uint64(ctx.BlockHeight()) + queryMeta.RegistrySpecBlockWindow)
// 				require.Equal(query.Id, uint64(0))
// 			},
// 		},
// 	}
// 	for _, tc := range testCases {
// 		s.Run(tc.name, func() {
// 			fmt.Println("TEST: ", tc.name)
// 			if tc.setup != nil {
// 				tc.setup()
// 			}
// 			reporterAcc := sample.AccAddressBytes()
// 			err := k.HandleBridgeDepositDirectReveal(ctx, queryId, tc.queryMeta, reporterAcc, "hash")
// 			if tc.err {
// 				require.Error(err)
// 			} else {
// 				require.NoError(err)
// 			}
// 			if tc.checks != nil {
// 				tc.checks()
// 			}
// 		})
// 	}
// }

func (s *KeeperTestSuite) TestBridgeRevealAtExpirationStaysOnQuery() {
	k := s.oracleKeeper
	ctx := s.ctx.WithBlockHeight(50).WithBlockTime(time.Now()).WithBlockGasMeter(storetypes.NewInfiniteGasMeter())
	s.registryKeeper.On("GetSpec", mock.Anything, "TRBBridgeV2").Return(bridgeSpec, nil)
	s.bridgeKeeper.On("GetPowerThreshold", mock.Anything).Return(uint64(0), collections.ErrNotFound).Maybe()
	reporter := sample.AccAddressBytes()

	queryData := func(deposit string) []byte {
		spec := registrytypes.DataSpec{AbiComponents: []*registrytypes.ABIComponent{
			{Name: "toLayer", FieldType: "bool"},
			{Name: "depositId", FieldType: "uint256"},
		}}
		bz, err := spec.EncodeData("TRBBridgeV2", `["true","`+deposit+`"]`)
		s.NoError(err)
		return bz
	}
	reveal := func(query types.QueryMeta, qData []byte) {
		s.NoError(k.HandleBridgeDepositDirectReveal(ctx, query, qData, reporter, bridgeDepositValue, 10, reportertypes.StakeSnapshotRef{}))
	}

	// Untipped reveal at the expiration height stays on that query and aggregates there.
	qData := queryData("1")
	qid := utils.QueryIDFromData(qData)
	reveal(types.QueryMeta{
		Id: 1, Amount: math.ZeroInt(), Expiration: 50, RegistrySpecBlockWindow: 2000,
		QueryData: qData, QueryType: "TRBBridgeV2",
	}, qData)
	stored, err := k.Query.Get(ctx, collections.Join(qid, uint64(1)))
	s.NoError(err)
	s.Equal(uint64(50), stored.Expiration)
	s.True(stored.HasRevealedReports)
	s.NoError(k.SetAggregatedReport(ctx))
	_, err = k.Query.Get(ctx, collections.Join(qid, uint64(1)))
	s.Error(err)
	agg, _, err := k.GetCurrentAggregateReport(ctx, qid)
	s.NoError(err)
	s.Equal(reporter.String(), agg.AggregateReporter)
	s.Equal(uint64(50), agg.Height)
	s.Equal(uint64(1), agg.MetaId)

	// Untipped reveal after expiration opens a new window and is not aggregated yet.
	qData = queryData("2")
	qid = utils.QueryIDFromData(qData)
	reveal(types.QueryMeta{
		Id: 8, Amount: math.ZeroInt(), Expiration: 40, RegistrySpecBlockWindow: 2000,
		QueryData: qData, QueryType: "TRBBridgeV2",
	}, qData)
	current, err := k.CurrentQuery(ctx, qid)
	s.NoError(err)
	s.NotEqual(uint64(8), current.Id)
	s.Equal(uint64(50)+2000, current.Expiration)
	s.NoError(k.SetAggregatedReport(ctx))
	still, err := k.CurrentQuery(ctx, qid)
	s.NoError(err)
	s.Equal(current.Id, still.Id)

	// Tipped reveal at the expiration height does not extend the window.
	qData = queryData("3")
	qid = utils.QueryIDFromData(qData)
	reveal(types.QueryMeta{
		Id: 3, Amount: math.NewInt(1), Expiration: 50, RegistrySpecBlockWindow: 2000,
		QueryData: qData, QueryType: "TRBBridgeV2",
	}, qData)
	stored, err = k.Query.Get(ctx, collections.Join(qid, uint64(3)))
	s.NoError(err)
	s.Equal(uint64(50), stored.Expiration)

	// Tipped reveal after expiration still reopens that meta id.
	qData = queryData("4")
	qid = utils.QueryIDFromData(qData)
	reveal(types.QueryMeta{
		Id: 4, Amount: math.NewInt(1), Expiration: 40, RegistrySpecBlockWindow: 2000,
		QueryData: qData, QueryType: "TRBBridgeV2",
	}, qData)
	stored, err = k.Query.Get(ctx, collections.Join(qid, uint64(4)))
	s.NoError(err)
	s.Equal(uint64(50)+2000, stored.Expiration)
}
