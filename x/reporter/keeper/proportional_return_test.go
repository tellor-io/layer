package keeper

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tellor-io/layer/x/reporter/types"

	"cosmossdk.io/math"
)

func legacyProportionalReturnAmounts(origins []*types.TokenOriginInfo, total, returnTotal math.Int) []math.Int {
	out := make([]math.Int, len(origins))
	remainders := make([]math.Int, len(origins))
	distributed := math.ZeroInt()
	for i, source := range origins {
		scaled := source.Amount.Mul(returnTotal)
		out[i] = scaled.Quo(total)
		remainders[i] = scaled.Mod(total)
		distributed = distributed.Add(out[i])
	}
	for dust := returnTotal.Sub(distributed); dust.IsPositive(); dust = dust.Sub(math.OneInt()) {
		best := -1
		for i := range origins {
			if !remainders[i].IsPositive() {
				continue
			}
			if best == -1 || remainders[i].GT(remainders[best]) {
				best = i
			}
		}
		if best == -1 {
			out[0] = out[0].Add(dust)
			break
		}
		out[best] = out[best].Add(math.OneInt())
		remainders[best] = math.ZeroInt()
	}
	return out
}

func TestProportionalReturnAmountsMatchesLegacy(t *testing.T) {
	cases := []struct {
		name      string
		amounts   []int64
		returnAmt int64
	}{
		{name: "one below total", amounts: []int64{1, 2, 3}, returnAmt: 5},
		{name: "exact full recovery", amounts: []int64{1, 2, 3}, returnAmt: 6},
		{name: "tied remainders", amounts: []int64{1, 1, 1}, returnAmt: 2},
		{name: "uneven amounts", amounts: []int64{2, 3, 5}, returnAmt: 7},
		{name: "repeated origin entries", amounts: []int64{7, 7, 7, 7}, returnAmt: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			origins := make([]*types.TokenOriginInfo, len(tc.amounts))
			total := math.ZeroInt()
			for i, amount := range tc.amounts {
				origins[i] = &types.TokenOriginInfo{Amount: math.NewInt(amount)}
				total = total.Add(origins[i].Amount)
			}
			want := legacyProportionalReturnAmounts(origins, total, math.NewInt(tc.returnAmt))
			got := proportionalReturnAmounts(origins, total, math.NewInt(tc.returnAmt))
			require.Equal(t, want, got)
			sum := math.ZeroInt()
			for i, amount := range got {
				require.False(t, amount.IsNegative())
				require.False(t, amount.GT(origins[i].Amount))
				sum = sum.Add(amount)
			}
			require.Equal(t, math.NewInt(tc.returnAmt), sum)
		})
	}
}

func TestOriginReturnAmountsFullRecoveryPreservesEveryOrigin(t *testing.T) {
	origins := []*types.TokenOriginInfo{{Amount: math.NewInt(2)}, {Amount: math.NewInt(2)}, {Amount: math.NewInt(2)}}
	got := originReturnAmounts(origins, math.NewInt(6), math.NewInt(6))
	require.Equal(t, []math.Int{math.NewInt(2), math.NewInt(2), math.NewInt(2)}, got)
}

func TestProportionalReturnAmountsHistoricalMismatchedTotalMatchesLegacy(t *testing.T) {
	origins := []*types.TokenOriginInfo{{Amount: math.OneInt()}, {Amount: math.OneInt()}}
	storedTotal := math.NewInt(9)
	returnTotal := math.NewInt(10)
	want := legacyProportionalReturnAmounts(origins, storedTotal, returnTotal)
	got := proportionalReturnAmounts(origins, storedTotal, returnTotal)
	require.Equal(t, want, got)
	require.Equal(t, []math.Int{math.NewInt(8), math.NewInt(2)}, got)
}

func TestProportionalReturnAmountsHistoricalLargeDustDoesNotOverflow(t *testing.T) {
	origins := []*types.TokenOriginInfo{{Amount: math.OneInt()}, {Amount: math.OneInt()}}
	storedTotal := math.NewInt(10)
	returnTotal := math.NewIntFromUint64(^uint64(0)).AddRaw(1)
	got := proportionalReturnAmounts(origins, storedTotal, returnTotal)
	require.Len(t, got, 2)
	require.Equal(t, returnTotal, got[0].Add(got[1]))
	// The legacy scan assigns one loya to each positive remainder, then the
	// residual to the first origin. The optimized path keeps that result in
	// closed form even when the residual exceeds uint64.
	base := returnTotal.Quo(storedTotal)
	dust := returnTotal.Sub(base.MulRaw(2))
	want := []math.Int{base.Add(dust).SubRaw(1), base.AddRaw(1)}
	require.Equal(t, want, got)
}
