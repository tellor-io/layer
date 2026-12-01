package keeper

import (
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"
)

func TestProportionalKeptAmountsRemainder(t *testing.T) {
	cases := []struct {
		name      string
		paid      []int64
		collected int64
		want      []int64
	}{
		{
			name:      "zero collected keeps nothing",
			paid:      []int64{5, 995},
			collected: 0,
			want:      []int64{0, 0},
		},
		{
			name:      "small payer loses the only remainder loya",
			paid:      []int64{5, 995},
			collected: 10,
			want:      []int64{0, 10},
		},
		{
			name:      "three payers split two loya across the tied remainders",
			paid:      []int64{1, 1, 1},
			collected: 2,
			want:      []int64{1, 1, 0},
		},
		{
			name:      "uneven shares sum to the collected total",
			paid:      []int64{1, 2, 3},
			collected: 4,
			want:      []int64{1, 1, 2},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			paid := make([]math.Int, len(tc.paid))
			total := math.ZeroInt()
			for i, amount := range tc.paid {
				paid[i] = math.NewInt(amount)
				total = total.Add(paid[i])
			}
			got := proportionalKeptAmounts(paid, total, math.NewInt(tc.collected))
			sum := math.ZeroInt()
			for i, share := range got {
				require.False(t, share.GT(paid[i]), "kept %s exceeds paid %s", share, paid[i])
				require.Equal(t, math.NewInt(tc.want[i]), share)
				sum = sum.Add(share)
			}
			require.Equal(t, math.NewInt(tc.collected), sum)
		})
	}
}

// legacyProportionalKeptAmounts is the pre-optimization scan. Keeping this
// small reference in the test makes the tie order and every boundary explicit.
func legacyProportionalKeptAmounts(paid []math.Int, paidTotal, collected math.Int) []math.Int {
	out := make([]math.Int, len(paid))
	remainders := make([]math.Int, len(paid))
	distributed := math.ZeroInt()
	for i, amount := range paid {
		scaled := amount.Mul(collected)
		out[i] = scaled.Quo(paidTotal)
		remainders[i] = scaled.Mod(paidTotal)
		distributed = distributed.Add(out[i])
	}
	for dust := collected.Sub(distributed); dust.IsPositive(); dust = dust.Sub(math.OneInt()) {
		best := -1
		for i := range paid {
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

func TestProportionalKeptAmountsMatchesLegacyAcrossBoundaries(t *testing.T) {
	cases := []struct {
		name      string
		paid      []int64
		collected int64
	}{
		{name: "one below total", paid: []int64{1, 2, 3}, collected: 5},
		{name: "exact total", paid: []int64{1, 2, 3}, collected: 6},
		{name: "small boundary", paid: []int64{1, 1, 1}, collected: 1},
		{name: "uneven tie", paid: []int64{2, 3, 5}, collected: 7},
		{name: "repeated payer amounts", paid: []int64{7, 7, 7, 7}, collected: 3},
		{name: "many tied remainders", paid: []int64{1, 1, 1, 1, 1}, collected: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			paid := make([]math.Int, len(tc.paid))
			total := math.ZeroInt()
			for i, amount := range tc.paid {
				paid[i] = math.NewInt(amount)
				total = total.Add(paid[i])
			}
			want := legacyProportionalKeptAmounts(paid, total, math.NewInt(tc.collected))
			got := proportionalKeptAmounts(paid, total, math.NewInt(tc.collected))
			require.Equal(t, want, got)
			sum := math.ZeroInt()
			for i, share := range got {
				require.False(t, share.IsNegative())
				require.False(t, share.GT(paid[i]))
				sum = sum.Add(share)
			}
			require.Equal(t, math.NewInt(tc.collected), sum)
		})
	}
}
