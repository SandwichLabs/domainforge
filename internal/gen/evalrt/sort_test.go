package evalrt

import (
	"math"
	"math/rand/v2"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

// sortInputs are the lists the copy of sort.Slice is held to it on:
// sorted, reversed, sawtooth, all equal, few distinct keys, NaN-heavy and
// random, at lengths through the insertion sort (12 and under), the
// median of three, the ninther (50 and over), partialInsertionSort and
// past the heap sort fallback's limit.
func sortInputs(r *rand.Rand) [][]float64 {
	var out [][]float64
	lengths := []int{0, 1, 2, 3, 7, 8, 12, 13, 20, 49, 50, 51, 64, 100, 199, 200, 257, 500, 1000, 2000}
	for _, n := range lengths {
		shapes := []func(i int) float64{
			func(i int) float64 { return float64(i) },
			func(i int) float64 { return float64(n - i) },
			func(i int) float64 { return float64(i % 7) },
			func(int) float64 { return 1 },
			func(int) float64 { return float64(r.IntN(3)) },
			func(int) float64 {
				if r.IntN(3) == 0 {
					return math.NaN()
				}
				return float64(r.IntN(5))
			},
			func(int) float64 { return r.Float64() },
			func(i int) float64 {
				if i%2 == 0 {
					return math.Copysign(0, -1)
				}
				return 0
			},
		}
		for _, f := range shapes {
			l := make([]float64, n)
			for i := range l {
				l[i] = f(i)
			}
			out = append(out, l)
		}
	}
	return out
}

// sortTrace sorts keys' indices with sort (the copy or sort.Slice) and
// cel-go's comparator on doubles (a NaN compares neither way), giving the
// order and every comparison made, by element.
func sortTrace(keys []float64, sortFn func(n int, less func(i, j int) bool, swap func(i, j int))) ([]int, [][2]int) {
	idx := make([]int, len(keys))
	for i := range idx {
		idx[i] = i
	}
	var calls [][2]int
	sortFn(len(idx), func(i, j int) bool {
		calls = append(calls, [2]int{idx[i], idx[j]})
		c, err := compare(keys[idx[i]], keys[idx[j]])
		return err == nil && c == -1
	}, func(i, j int) { idx[i], idx[j] = idx[j], idx[i] })
	return idx, calls
}

// A comparator that answers at random (the same answers, in the same
// order, for the copy and sort.Slice) makes bad pivots, so the heap sort
// fallback runs too.
func TestSort_CopyIsSortSliceOnARandomComparator(t *testing.T) {
	for _, n := range []int{13, 50, 64, 200, 1000, 3000} {
		for seed := range uint64(4) {
			run := func(copied bool) ([]int, [][2]int) {
				r := rand.New(rand.NewPCG(seed, 9))
				idx := make([]int, n)
				for i := range idx {
					idx[i] = i
				}
				var calls [][2]int
				// McIlroy's adversary (seed 0 and 1) or random answers.
				gas := n
				val := make([]int, n)
				for i := range val {
					val[i] = gas
				}
				solid, candidate := 0, -1
				less := func(i, j int) bool {
					x, y := idx[i], idx[j]
					calls = append(calls, [2]int{x, y})
					if seed == 3 {
						return true // every partition unbalanced: the heap sort fallback
					}
					if seed >= 2 {
						return r.IntN(3) == 0
					}
					if val[x] == gas && val[y] == gas {
						if x == candidate {
							val[x] = solid
						} else {
							val[y] = solid
						}
						solid++
					}
					if val[x] == gas {
						candidate = x
					} else if val[y] == gas {
						candidate = y
					}
					return val[x] < val[y]
				}
				if copied {
					pdqSlice(n, lessSwap{less: less, swap: func(i, j int) { idx[i], idx[j] = idx[j], idx[i] }})
				} else {
					sort.Slice(idx, less)
				}
				return idx, calls
			}
			gotOrder, gotCalls := run(true)
			wantOrder, wantCalls := run(false)
			require.Equal(t, wantOrder, gotOrder, "order, %d", n)
			require.Equal(t, wantCalls, gotCalls, "comparisons, %d", n)
		}
	}
}

func TestSort_CopyIsSortSlice(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 2026))
	for _, keys := range sortInputs(r) {
		gotOrder, gotCalls := sortTrace(keys, func(n int, less func(i, j int) bool, swap func(i, j int)) {
			pdqSlice(n, lessSwap{less: less, swap: swap})
		})
		// sort.Slice on the index list itself: its less sees the indices
		// it holds at i and j, as the copy's does.
		idx := make([]int, len(keys))
		for i := range idx {
			idx[i] = i
		}
		var calls [][2]int
		sort.Slice(idx, func(i, j int) bool {
			calls = append(calls, [2]int{idx[i], idx[j]})
			c, err := compare(keys[idx[i]], keys[idx[j]])
			return err == nil && c == -1
		})
		require.Equal(t, idx, gotOrder, "order, %d keys", len(keys))
		require.Equal(t, calls, gotCalls, "comparisons, %d keys", len(keys))
	}
}

// pdqsort's heap sort fallback, which no input above reaches (pattern
// breaking defeats the adversaries), sorts as a heap sort does.
func TestSort_HeapSortSorts(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 2026))
	for _, n := range []int{0, 1, 2, 5, 13, 100, 1001} {
		l := make([]int, n)
		for i := range l {
			l[i] = r.IntN(50)
		}
		heapSort(lessSwap{less: func(i, j int) bool { return l[i] < l[j] }, swap: func(i, j int) { l[i], l[j] = l[j], l[i] }}, 0, n)
		require.True(t, sort.IntsAreSorted(l), "%d", n)
	}
}
