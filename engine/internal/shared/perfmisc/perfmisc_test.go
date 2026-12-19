package perfmisc

import (
	"math/big"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

func TestOrdinal(t *testing.T) {
	cases := map[int]string{1: "1st", 2: "2nd", 3: "3rd", 4: "4th", 11: "11th", 12: "12th", 13: "13th", 20: "20th", 21: "21st", 22: "22nd", 101: "101st", 111: "111st"}
	for position, expected := range cases {
		if got := Ordinal(position); got != expected {
			t.Errorf("Ordinal(%d) = %q, want %q", position, got, expected)
		}
	}
}

func TestMajorOf(t *testing.T) {
	cases := map[string]int{"4.18.2": 4, "^4.18.2": 4, "~4": 4, " v5.x ": 5, "=4.*": 4, "5.0.0-beta.1": 5}
	for versionRange, expected := range cases {
		got := majorOf(versionRange)
		if got == nil || *got != expected {
			t.Errorf("majorOf(%q) = %v, want %d", versionRange, got, expected)
		}
	}
	for _, versionRange := range []string{">=4 <6", "workspace:*", "catalog:", "latest", ""} {
		if got := majorOf(versionRange); got != nil {
			t.Errorf("majorOf(%q) = %d, want none", versionRange, *got)
		}
	}
}

func TestDirName(t *testing.T) {
	cases := map[string]string{"/a/b/c.ts": "/a/b", "/a": "/", "/": "/", "C:/a/b.ts": "C:/a", "C:/a": "C:/", "C:/": "C:/", "a": ".", "a/b": "a"}
	for file, expected := range cases {
		if got := dirName(file); got != expected {
			t.Errorf("dirName(%q) = %q, want %q", file, got, expected)
		}
	}
}

func TestNanosecondsAndImpact(t *testing.T) {
	if nanoseconds("123456789012345678901") != nil {
		t.Error("21 digits must be rejected")
	}
	if nanoseconds("18446744073709551616") != nil {
		t.Error("above the OTLP maximum must be rejected")
	}
	if nanoseconds("18446744073709551615") == nil {
		t.Error("the OTLP maximum is valid")
	}
	if nanoseconds(1.5) != nil || nanoseconds(-1.0) != nil || nanoseconds("-1") != nil || nanoseconds(nil) != nil {
		t.Error("fractions, negatives and missing values must be rejected")
	}
	timing := NewSpanTiming()
	timing.Add(TimedSpan{StartTimeUnixNano: "1000000", EndTimeUnixNano: "3000000"})
	timing.Add(TimedSpan{StartTimeUnixNano: float64(2000000), EndTimeUnixNano: "6000000"})
	timing.Add(TimedSpan{StartTimeUnixNano: "10000000", EndTimeUnixNano: "11000000"})
	impact := timing.Impact()
	if impact == nil || impact.Before != 6.0 || impact.After != 4.0 || impact.Unit != "ms" || impact.Kind != model.LoopImpactKindEstimated {
		t.Fatalf("unexpected impact %+v", impact)
	}
	timing.Add(TimedSpan{StartTimeUnixNano: "5", EndTimeUnixNano: "1"})
	if timing.Valid || timing.Intervals != nil || timing.Impact() != nil {
		t.Error("an invalid span voids the group")
	}
	if NewSpanTiming().Impact() != nil {
		t.Error("an empty group has no impact")
	}
	_ = big.NewInt
}

func TestLabels(t *testing.T) {
	if got := LabelList([]string{"a"}); got != "`a`" {
		t.Errorf("LabelList one = %q", got)
	}
	if got := LabelList([]string{"a", "b", "c"}); got != "`a`, `b` and `c`" {
		t.Errorf("LabelList many = %q", got)
	}
	if got := IndexLabel(IndexSummary{Keys: []IndexSummaryKey{{Column: "a"}, {}}}); got != "the index on (`a`, `undefined`)" {
		t.Errorf("IndexLabel = %q", got)
	}
	if got := IndexLabel(IndexSummary{Name: "idx"}); got != "`idx`" {
		t.Errorf("IndexLabel named = %q", got)
	}
}

func TestScanPhraseAndCaveat(t *testing.T) {
	rows := 1234567
	info := &TableInfo{Rows: &rows, CapturedOn: "2026-01-02"}
	if got := ScanPhrase(info); got != "so this lookup scans about 1,234,567 rows (estimated from the snapshot of 2026-01-02)" {
		t.Errorf("ScanPhrase = %q", got)
	}
	unknown := &TableInfo{Dialect: "mongo"}
	if got := ScanPhrase(unknown); got != "so this lookup scans the collection as it grows" {
		t.Errorf("ScanPhrase unknown = %q", got)
	}
	if got := SizeCaveat(unknown); got != " Collection size is unknown; pass `--schema` to gate this rule by row count." {
		t.Errorf("SizeCaveat = %q", got)
	}
	if SizeCaveat(info) != "" {
		t.Error("a known size has no caveat")
	}
}

func TestRuleIDs(t *testing.T) {
	ids := RuleIDs()
	if ids.KnownRules.Len() != len(ids.SourceRules)+len(ids.IndexRules)+len(ids.DatabaseRules) {
		t.Error("known rules must be the union of the three lists")
	}
	if ids.ImpactByRule.Len() != 166 || ids.DescriptionByRule.Len() != 166 {
		t.Errorf("impact %d, description %d", ids.ImpactByRule.Len(), ids.DescriptionByRule.Len())
	}
	if level, _ := ids.ImpactByRule.Get("angular-default-change-detection"); level != model.ImpactLevelLow {
		t.Errorf("impact = %q", level)
	}
	_ = jskit.NewSet[string]
}
