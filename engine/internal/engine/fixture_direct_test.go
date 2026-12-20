package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestDirectPredicateNoteOnlyWarnsForPredicatesTheEntryCanRead(t *testing.T) {
	for _, test := range []struct {
		entry, repeated, packageType, warning string
	}{
		{"checkPrismaRawTemplate", "false", "false", ""},
		{"checkRedisCall", `"isRepeated"`, "false", ""},
		{"backend-mastery.check", "false", `"typeFromPackage"`, ""},
		{"collectPhase5PerfFindings", "false", `"typeFromPackage"`, ""},
		{guardQueryEntry, "false", "false", directIsPackageType},
		{"checkRedisCall", "false", "false", directIsRepeated},
		{"new.check", "false", "false", "isRepeated and isPackageType"},
	} {
		golden := &fixtureGolden{Checker: "perf", Entry: test.entry, Policy: map[string]json.RawMessage{
			directIsRepeated:    json.RawMessage(test.repeated),
			directIsPackageType: json.RawMessage(test.packageType),
		}}
		if got := strings.Join(inertPredicates(golden), " and "); got != test.warning {
			t.Errorf("%s: got warning for %q, want %q", test.entry, got, test.warning)
		}
	}
}

func TestDirectPerformancePredicateDescriptors(t *testing.T) {
	context := &rule.Context{Program: &rule.Program{}}
	for _, test := range []struct {
		key, value string
		supported  bool
	}{
		{directIsRepeated, `"isRepeated"`, true},
		{directIsPackageType, `"typeFromPackage"`, true},
		{directIsPackageType, "false", true},
		{directIsRepeated, "true", false},
		{directIsRepeated, `"typeFromPackage"`, false},
		{directIsPackageType, `"otherCallback"`, false},
		{directIsPackageType, "null", false},
	} {
		golden := &fixtureGolden{Checker: "perf", Entry: "checkRedisCall", Policy: map[string]json.RawMessage{
			test.key: json.RawMessage(test.value),
		}}
		err := checkDirectArguments(golden, context)
		var skipped unsupportedFixture
		if (test.supported && err != nil) || (!test.supported && !errors.As(err, &skipped)) {
			t.Errorf("%s=%s: supported=%t, got %v", test.key, test.value, test.supported, err)
		}
	}
}
