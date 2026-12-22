// Package arith holds the integer helpers the packages share.
package arith

import (
	"fmt"
	"math"
	"slices"
)

// GCD returns the greatest common divisor of a and b, 1 when both are 0.
func GCD(a, b uint64) uint64 {
	for b != 0 {
		a, b = b, a%b
	}
	if a == 0 {
		return 1
	}
	return a
}

// TimecodeMs converts v timecode units of scale nanoseconds to milliseconds.
func TimecodeMs(v, scale int64) (int64, error) {
	if scale != 0 && (v > math.MaxInt64/scale || v < math.MinInt64/scale) {
		return 0, fmt.Errorf("timecode overflow: %d * %d", v, scale)
	}
	return v * scale / 1_000_000, nil
}

// SortedUnique sorts times in place and returns them without duplicates, nil when empty.
func SortedUnique(times []int64) []int64 {
	if len(times) == 0 {
		return nil
	}
	slices.Sort(times)
	return slices.Compact(times)
}
