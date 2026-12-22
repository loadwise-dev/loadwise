package maint

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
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

var compilerVersion = regexp.MustCompile(`TypeScript \d+\.\d+\.\d+`)

// TestJavaScriptFixtures replays testdata/<case>.json: findings over the files of testdata/<case>, with the fixes the
// built JavaScript attachSiteFixes gave them. They cover rules and branches the recorded scans never reach.
// testdata/ported holds what the TypeScript fix tests gave the builders.
func TestJavaScriptFixtures(t *testing.T) {
	var cases []string
	for _, folder := range []string{"testdata", filepath.Join("testdata", "ported")} {
		found, err := filepath.Glob(filepath.Join(folder, "*.json"))
		if err != nil || len(found) == 0 {
			t.Fatalf("no fixtures in %s: %v", folder, err)
		}
		cases = append(cases, found...)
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
			root, err := filepath.Abs(strings.TrimSuffix(file, ".json"))
			if err != nil {
				t.Fatal(err)
			}
			options := recordedOptions(golden.Decode(recorded.Get("options")), root)
			Attach(findings, newDiskLoader(root), options)
			checked, fixes := 0, 0
			defer func() {
				t.Logf("%d findings checked, %d with a fix", checked, fixes)
			}()
			for index, finding := range findings {
				// The strictness preview is not a registry builder: Options.StrictnessPreview turns it on.
				if _, ported := registry[finding.Str("ruleId")]; !ported && finding.Str("ruleId") != "tsconfig-strict-disabled" {
					continue
				}
				checked++
				if finding.Has("fix") {
					fixes++
				}
				got := stringify(finding.Get("fix"))
				want := stringify(after[index].(*jsv.Object).Get("fix"))
				// The strictness preview names the compiler that typechecked, which is not the same one.
				got, want = compilerVersion.ReplaceAllString(got, ""), compilerVersion.ReplaceAllString(want, "")
				site := fmt.Sprintf("%s:%v", finding.Str("file"), finding.Get("line"))
				if got != want && !unionOrderDivergences[name+" "+site] {
					t.Errorf("%s %s:%v:%v\n got: %s\nwant: %s", finding.Str("ruleId"), finding.Str("file"),
						finding.Get("line"), finding.Get("column"), got, want)
				}
			}
		})
	}
}
