package types

import (
	"slices"

	"cosmossdk.io/math"
)

// AllocateByLargestRemainder replaces each weight with its share of target.
// Equal remainders favor the earlier input. totalWeight is the stored weight
// sum used for the original allocation.
func AllocateByLargestRemainder(weights []math.Int, totalWeight, target math.Int) {
	type share struct {
		index     int
		remainder math.Int
	}
	ranked := make([]share, 0, len(weights))
	distributed := math.ZeroInt()
	for i, weight := range weights {
		scaled := weight.Mul(target)
		weights[i] = scaled.Quo(totalWeight)
		distributed = distributed.Add(weights[i])
		if rem := scaled.Mod(totalWeight); rem.IsPositive() {
			ranked = append(ranked, share{index: i, remainder: rem})
		}
	}

	dust := target.Sub(distributed)
	if !dust.IsPositive() || len(weights) == 0 {
		return
	}
	// A historical origin snapshot can disagree with its stored total. The
	// original allocation gave any dust left after all remainders to index 0.
	count := math.NewIntFromUint64(uint64(len(ranked)))
	if dust.GT(count) {
		weights[0] = weights[0].Add(dust.Sub(count))
		dust = count
	}
	slices.SortFunc(ranked, func(a, b share) int {
		switch {
		case a.remainder.GT(b.remainder):
			return -1
		case a.remainder.LT(b.remainder):
			return 1
		default:
			return a.index - b.index
		}
	})
	for _, s := range ranked[:dust.Uint64()] {
		weights[s.index] = weights[s.index].AddRaw(1)
	}
}
