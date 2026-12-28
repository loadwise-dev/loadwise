package reportcontext

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestLoopImpactUsesScanSnapshot(t *testing.T) {
	for _, test := range []struct {
		name, snapshot, expected string
	}{
		{"no measurement", "", `{"kind":"estimated","before":"N","after":1,"unit":"round trips","method":"query count model"}`},
		{"mongo ping", `{"version":1,"dialect":"mongo","roundTrip":{"medianMs":2.5,"runs":3,"kind":"measured"},"capturedAt":"2026-12-19T20:00:00Z","tables":{}}`,
			`{"kind":"estimated","measured":["after"],"before":2500,"after":2.5,"unit":"ms","method":"round trip measured (median of 3 ping from the CLI host on 2026-12-19) x 1,000 illustrative items; excludes query execution"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			context := &rule.Context{Scan: &rule.Scan{Snapshot: json.RawMessage(test.snapshot)}}
			impact, err := json.Marshal(LoopImpact(context))
			if err != nil || string(impact) != test.expected {
				t.Fatalf("impact = %s, error = %v", impact, err)
			}
		})
	}
}
