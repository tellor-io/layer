package keeper

import (
	"context"

	"github.com/tellor-io/layer/x/dispute/types"

	errorsmod "cosmossdk.io/errors"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
)

func (k msgServer) UpdateMaxRoundOnePayers(ctx context.Context, msg *types.MsgUpdateMaxRoundOnePayers) (*types.MsgUpdateMaxRoundOnePayersResponse, error) {
	authority := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	if msg.Authority != authority {
		return nil, errorsmod.Wrapf(govtypes.ErrInvalidSigner, "expected governance authority %s, got %s", authority, msg.Authority)
	}
	if err := msg.ValidateBasic(); err != nil {
		return nil, err
	}
	params, err := k.Params.Get(ctx)
	if err != nil {
		return nil, err
	}
	params.MaxRoundOnePayers = msg.MaxRoundOnePayers
	if err := k.Params.Set(ctx, params); err != nil {
		return nil, err
	}
	return &types.MsgUpdateMaxRoundOnePayersResponse{}, nil
}
