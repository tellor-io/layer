package keeper

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	cosmosmath "cosmossdk.io/math"
)

func TestRoundOneMinimumContribution(t *testing.T) {
	tests := []struct {
		name      string
		quote     cosmosmath.Int
		maxPayers uint64
		want      cosmosmath.Int
		wantErr   bool
	}{
		{name: "default reserves finisher", quote: cosmosmath.NewInt(100), maxPayers: 100, want: cosmosmath.NewInt(2)},
		{name: "exact division", quote: cosmosmath.NewInt(99), maxPayers: 100, want: cosmosmath.NewInt(1)},
		{name: "two payer limit", quote: cosmosmath.NewInt(7), maxPayers: 2, want: cosmosmath.NewInt(7)},
		{name: "legacy snapshot", quote: cosmosmath.NewInt(100), maxPayers: 0, want: cosmosmath.ZeroInt()},
		{name: "max uint64 is overflow safe", quote: cosmosmath.NewIntFromUint64(math.MaxUint64), maxPayers: math.MaxUint64, want: cosmosmath.NewInt(2)},
		{name: "one payer is invalid", quote: cosmosmath.NewInt(100), maxPayers: 1, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := roundOneMinimumContribution(tt.quote, tt.maxPayers)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
