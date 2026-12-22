package arith

import (
	"math"
	"slices"
	"strings"
	"testing"
)

func TestGCD(t *testing.T) {
	for _, c := range []struct{ a, b, want uint64 }{
		{0, 0, 1}, {4, 0, 4}, {5, 0, 5}, {0, 5, 5}, {12, 8, 4}, {15, 5, 5}, {7, 1, 1}, {7, 3, 1}, {17, 13, 1}, {100, 50, 50}, {2560, 720, 80},
	} {
		if got := GCD(c.a, c.b); got != c.want {
			t.Errorf("GCD(%d,%d) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestTimecodeMs(t *testing.T) {
	for _, c := range []struct{ v, scale, want int64 }{
		{1000, 1_000_000, 1000}, {-5, 1_000_000, -5}, {3, 500_000, 1}, {500, 0, 0},
	} {
		if got, err := TimecodeMs(c.v, c.scale); err != nil || got != c.want {
			t.Errorf("TimecodeMs(%d,%d) = %d, %v, want %d", c.v, c.scale, got, err, c.want)
		}
	}
	for _, v := range []int64{math.MaxInt64, math.MinInt64} {
		if _, err := TimecodeMs(v, 2); err == nil || !strings.Contains(err.Error(), "overflow") {
			t.Errorf("TimecodeMs(%d,2): %v, want an overflow", v, err)
		}
	}
}

func TestSortedUnique(t *testing.T) {
	if got := SortedUnique([]int64{}); got != nil {
		t.Errorf("empty = %v, want nil", got)
	}
	if got := SortedUnique([]int64{40, 0, 40, 20, 0}); !slices.Equal(got, []int64{0, 20, 40}) {
		t.Errorf("got %v, want [0 20 40]", got)
	}
}
