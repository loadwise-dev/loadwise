// Span timing of trace evidence: the time a group of spans covers.
package perfmisc

import (
	"math"
	"math/big"
	"sort"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

const nanosecondsPerMillisecond = 1e6

// maxOtlpTimestamp is (1n << 64n) - 1n.
var maxOtlpTimestamp = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(1))

// nanoseconds is nanoseconds(value) of span-timing.ts; nil where TypeScript returns undefined.
func nanoseconds(value any) *big.Int {
	var timestamp *big.Int
	switch typed := value.(type) {
	case string:
		// /^\d{1,20}$/: ASCII digits only.
		if len(typed) < 1 || len(typed) > 20 {
			return nil
		}
		for index := 0; index < len(typed); index++ {
			if typed[index] < '0' || typed[index] > '9' {
				return nil
			}
		}
		timestamp, _ = new(big.Int).SetString(typed, 10)
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed != math.Trunc(typed) {
			return nil
		}
		timestamp, _ = new(big.Float).SetFloat64(typed).Int(nil)
	case int:
		timestamp = big.NewInt(int64(typed))
	case int64:
		timestamp = big.NewInt(typed)
	default:
		return nil
	}
	if timestamp.Sign() >= 0 && timestamp.Cmp(maxOtlpTimestamp) <= 0 {
		return timestamp
	}
	return nil
}

// TimedSpan is one OTLP span; the timestamps arrive as strings or numbers (any), and either may be missing (nil).
type TimedSpan struct {
	StartTimeUnixNano any
	EndTimeUnixNano   any
}

// SpanTiming collects the start/end times of one group of spans. A single missing or invalid timestamp voids the
// whole group, because a partial union would understate the cost.
type SpanTiming struct {
	// Intervals is nil where TypeScript has null. Each interval is [start, end].
	Intervals [][2]*big.Int
	Valid     bool
}

// NewSpanTiming is the class's field initialisers: no intervals yet and valid.
func NewSpanTiming() *SpanTiming {
	return &SpanTiming{Intervals: [][2]*big.Int{}, Valid: true}
}

func (timing *SpanTiming) Add(span TimedSpan) {
	if !timing.Valid || timing.Intervals == nil {
		return
	}
	start := nanoseconds(span.StartTimeUnixNano)
	end := nanoseconds(span.EndTimeUnixNano)
	if start == nil || end == nil || end.Cmp(start) < 0 {
		timing.Valid = false
		timing.Intervals = nil
		return
	}
	timing.Intervals = append(timing.Intervals, [2]*big.Int{start, end})
}

// Impact is nil where TypeScript returns undefined.
func (timing *SpanTiming) Impact() *model.LoopImpact {
	if !timing.Valid || len(timing.Intervals) == 0 {
		return nil
	}
	sorted := append([][2]*big.Int(nil), timing.Intervals...)
	sort.SliceStable(sorted, func(left, right int) bool { return sorted[left][0].Cmp(sorted[right][0]) < 0 })
	union := new(big.Int)
	slowest := new(big.Int)
	currentStart, currentEnd := sorted[0][0], sorted[0][1]
	for _, interval := range sorted {
		start, end := interval[0], interval[1]
		if length := new(big.Int).Sub(end, start); length.Cmp(slowest) > 0 {
			slowest = length
		}
		if start.Cmp(currentEnd) > 0 {
			union.Add(union, new(big.Int).Sub(currentEnd, currentStart))
			currentStart = start
			currentEnd = end
		} else if end.Cmp(currentEnd) > 0 {
			currentEnd = end
		}
	}
	union.Add(union, new(big.Int).Sub(currentEnd, currentStart))
	return &model.LoopImpact{
		Kind:     model.LoopImpactKindEstimated,
		Measured: []string{"before"},
		Before:   bigToNumber(union) / nanosecondsPerMillisecond,
		After:    bigToNumber(slowest) / nanosecondsPerMillisecond,
		Unit:     "ms",
		Method:   "OTLP start/end times; after assumes one batched operation costs as much as the slowest span",
	}
}

// bigToNumber is Number(bigint): rounded to the nearest double.
func bigToNumber(value *big.Int) float64 {
	number, _ := new(big.Float).SetInt(value).Float64()
	return number
}
