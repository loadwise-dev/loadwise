package sourcetest

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// CheckAutomaticFix parses each output independently before the snapshot tests
// flatten edits from multiple targets for comparison.
func CheckAutomaticFix(t *testing.T, file *sitefix.File, loader sitefix.Loader, result *sitefix.Result) {
	t.Helper()
	if result.RequiresReview || result.RequiresExplicitSelection {
		return
	}
	if len(result.Edits) > 0 {
		CheckSyntax(t, file.Name, file.Text, sitefix.ApplyEdits(file.Text, result.Edits))
	}
	for _, target := range result.Targets {
		if target.Create {
			CheckSyntax(t, target.File, "", target.Text)
			continue
		}
		source := loader.Load(target.File)
		if source == nil {
			t.Fatalf("missing edit target %s", target.File)
		}
		CheckSyntax(t, target.File, source.Text, sitefix.ApplyEdits(source.Text, target.Edits))
	}
	if created := result.CreatedModule; created != nil {
		CheckSyntax(t, created.File, "", created.Text)
	}
}

// CheckSyntax compares diagnostics by code and multiplicity. Coordinates can
// move after a rewrite and a removed error cannot pay for a different one.
func CheckSyntax(t *testing.T, name, before, after string) {
	t.Helper()
	diagnostics := func(text string) map[int32]int {
		t.Helper()
		file := name
		if sharedmisc.IsComponentFile(name) {
			script, err := sharedmisc.ExtractComponentScript(name, text)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if script == nil {
				return nil
			}
			file, text = name+script.Extension, script.Text
		}
		kind := sitefix.ScriptKindOf(file)
		if kind == core.ScriptKindUnknown {
			return nil
		}
		source := sitefix.Parse(file, text, kind)
		counts := map[int32]int{}
		for _, diagnostic := range source.Diagnostics() {
			counts[diagnostic.Code()]++
		}
		for _, diagnostic := range source.JSDiagnostics() {
			counts[diagnostic.Code()]++
		}
		return counts
	}
	baseline := diagnostics(before)
	for code, count := range diagnostics(after) {
		if count > baseline[code] {
			t.Errorf("%s: fix introduced TS%d (%d before, %d after)", name, code, baseline[code], count)
		}
	}
}
