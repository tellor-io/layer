package types

import (
	"encoding/json"
	"fmt"

	"github.com/cosmos/cosmos-sdk/codec"
)

// this line is used by starport scaffolding # genesis/types/import

// DefaultIndex is the default global index
const DefaultIndex uint64 = 1

// DefaultGenesis returns the default genesis state
func DefaultGenesis() *GenesisState {
	return &GenesisState{
		// this line is used by starport scaffolding # genesis/types/default
		Params: DefaultParams(),
	}
}

// Validate performs basic genesis state validation returning an error upon any
// failure.
func (gs GenesisState) Validate() error {
	// this line is used by starport scaffolding # genesis/types/validate

	if err := gs.Params.Validate(); err != nil {
		return err
	}
	for _, entry := range gs.Disputes {
		if entry != nil && entry.Dispute != nil && entry.Dispute.MaxRoundOnePayers == 1 {
			return fmt.Errorf("invalid payer limit 1 for dispute %d", entry.DisputeId)
		}
	}
	return nil
}

// DecodeGenesis supplies the new parameter when reading older genesis JSON.
// An explicitly encoded zero is still rejected by Validate.
func DecodeGenesis(cdc codec.JSONCodec, bz json.RawMessage) (GenesisState, error) {
	state := GenesisState{Params: Params{MaxRoundOnePayers: DefaultMaxRoundOnePayers}}
	err := cdc.UnmarshalJSON(bz, &state)
	return state, err
}

func GetGenesisStateFromAppState(cdc codec.JSONCodec, appState map[string]json.RawMessage) *GenesisState {
	if bz := appState[ModuleName]; bz != nil {
		state, err := DecodeGenesis(cdc, bz)
		if err != nil {
			panic(err)
		}
		return &state
	}
	return &GenesisState{Params: Params{MaxRoundOnePayers: DefaultMaxRoundOnePayers}}
}
