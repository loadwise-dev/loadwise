package maint

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

// unionOrderDivergences are the fixture sites where the fix lists an extracted parameter's union in another order than
// TypeScript did (`1 | 2 | 3` for `2 | 1 | 3`, `Cell | Row` for `Row | Cell`): the source declares no such type to
// take the order from.
var unionOrderDivergences = map[string]bool{
	"extract-block-types src/types.ts:605": true,
	"extract-block-types src/types.ts:622": true,
}

// TestJavaScriptFixtures replays testdata/<case>.json: findings over the files of testdata/<case>, with the fixes the
// built JavaScript attachSiteFixes gave them. They cover rules and branches the recorded scans never reach.
func TestJavaScriptFixtures(t *testing.T) {
	cases, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil || len(cases) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	registry := Builders()
	sitefix.PanicHook = func(finding *jsv.Object, value any) {
		t.Errorf("%s builder panicked on %s: %v\n%s", finding.Str("ruleId"), finding.Str("file"), value, debug.Stack())
	}
	defer func() { sitefix.PanicHook = nil }()
	for _, file := range cases {
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		t.Run(name, func(t *testing.T) {
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			value, err := jsv.Parse(string(text))
			if err != nil {
				t.Fatal(err)
			}
			recorded := value.(*jsv.Object)
			before, _ := recorded.Array("before")
			after, _ := recorded.Array("after")
			findings := make([]*jsv.Object, len(before))
			for index, item := range before {
				findings[index] = item.(*jsv.Object)
			}
			root, err := filepath.Abs(filepath.Join("testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			options := recordedOptions(recorded.Get("options"), root)
			Attach(findings, newDiskLoader(root), options)
			checked, fixes := 0, 0
			defer func() {
				t.Logf("%d findings checked, %d with a fix", checked, fixes)
			}()
			for index, finding := range findings {
				if _, ported := registry[finding.Str("ruleId")]; !ported {
					continue
				}
				checked++
				if finding.Has("fix") {
					fixes++
				}
				got, want := stringify(finding.Get("fix")), stringify(after[index].(*jsv.Object).Get("fix"))
				site := fmt.Sprintf("%s:%v", finding.Str("file"), finding.Get("line"))
				if got != want && !unionOrderDivergences[name+" "+site] {
					t.Errorf("%s %s:%v:%v\n got: %s\nwant: %s", finding.Str("ruleId"), finding.Str("file"),
						finding.Get("line"), finding.Get("column"), got, want)
				}
			}
		})
	}
}
