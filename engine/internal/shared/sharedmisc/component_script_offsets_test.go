package sharedmisc_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func extracted(t *testing.T, name string, source string) *sharedmisc.ExtractedScript {
	t.Helper()
	script, err := sharedmisc.ExtractComponentScript(name, source)
	if err != nil {
		t.Fatal(err)
	}
	return script
}

func TestBlankingKeepsScriptOffsetsAndDropsEverythingElse(t *testing.T) {
	vue := "<template><p>{{ a }}</p></template>\r\n<script>\nexport default { name: 'A' };\n</script>\n" +
		"<script setup lang=\"ts\">\nconst a = 1;\n</script>\n<script src=\"./x.js\"></script>\n" +
		"<script type=\"text/x-template\">const no = 1;</script>"
	script := extracted(t, "A.vue", vue)
	if script == nil || script.Extension != ".ts" || script.Text[len(vue):] != "\nexport {};\n" {
		t.Fatalf("%+v", script)
	}
	blanked := script.Text[:len(vue)]
	for _, code := range []string{"export default { name: 'A' };", "const a = 1;"} {
		if strings.Index(blanked, code) != strings.Index(vue, code) {
			t.Errorf("%q moved", code)
		}
	}
	if strings.Contains(blanked, "const no") || strings.Contains(blanked, "template") || !strings.Contains(blanked, "\r\n") ||
		strings.Count(blanked, "\n") != strings.Count(vue, "\n") {
		t.Errorf("blanked %q", blanked)
	}
	svelte := extracted(t, "Grid.svelte", "<script module>\n  export const gap = 16;\n</script>\n<script lang=\"ts\">\n  let { cards } = $props();\n</script>\n"+
		"<svelte:head><script src=\"https://example.test/analytics.js\"></script></svelte:head>\n")
	if !strings.Contains(svelte.Text, "export const gap = 16;") || !strings.Contains(svelte.Text, "let { cards } = $props();") ||
		strings.Contains(svelte.Text, "analytics") {
		t.Errorf("svelte %q", svelte.Text)
	}
	if tsx := extracted(t, "B.vue", "<script setup lang=\"tsx\">\nconst a = <p />;\n</script>"); tsx.Extension != ".tsx" {
		t.Errorf("extension %s", tsx.Extension)
	}
	for name, source := range map[string]string{"C.vue": "<template><p /></template>", "D.vue": "<script lang=\"coffee\">\na = 1\n</script>"} {
		if none := extracted(t, name, source); none != nil {
			t.Errorf("%s: %+v", name, none)
		}
	}
}

func TestACommentedScriptTakesNoScriptOffsets(t *testing.T) {
	const body = "const count = 1;"
	block := "<script>" + body + "</script>"
	source := "<!-- " + block + " -->\r\n" + block
	for _, name := range []string{"Page.vue", "Page.svelte"} {
		if script := extracted(t, name, source); strings.Index(script.Text, body) != strings.LastIndex(source, body) {
			t.Errorf("%s: %q", name, script.Text)
		}
		if sharedmisc.IsInComponentScript(name, source, strings.Index(source, body)) ||
			!sharedmisc.IsInComponentScript(name, source, strings.LastIndex(source, body)) {
			t.Errorf("%s: the commented block counts as a script", name)
		}
	}
	if sharedmisc.IsInComponentScript("grid.ts", body, 0) {
		t.Error("a module has no component script")
	}
}

func TestComponentFindingKeepsItsFixOutsideScripts(t *testing.T) {
	finding := rule.NewFinding("/app/grid.ts", 1, 1, "x", "m")
	related := rule.NewObject().Set("file", "/app/Row.svelte.loadwise-script.tsx")
	finding.Set("fix", "plan").Set("related", []*rule.Object{related})
	sharedmisc.ToComponentFinding(finding, "/app/grid.ts")
	if _, kept := finding.Get("fix"); !kept {
		t.Error("a module finding lost its fix")
	}
	if file, _ := related.Get("file"); file != "/app/Row.svelte" {
		t.Errorf("related file %v", file)
	}
}

func TestVirtualScriptsAreReadByTheCasingPolicyOfTheRoots(t *testing.T) {
	for _, foldsCase := range []bool{true, false} {
		canonical := func(file string) string { return file }
		if foldsCase {
			canonical = strings.ToLower
		}
		fileSystem := vfstest.FromMap(map[string]string{"/app/Card.vue": "<script>const value = 1;</script>"}, true)
		skipped := []model.SkippedFile{}
		scripts := sharedmisc.NewComponentScripts(scannedComponents{fileSystem, &rule.Scan{CurrentDirectory: "/app"}}, &skipped, canonical)
		roots := scripts.Select([]string{"/app/Card.vue"}, func(string) bool { return true }, func(string) bool { return true }).Roots
		if len(roots) != 1 {
			t.Fatalf("roots %v, skipped %v", roots, skipped)
		}
		if _, found := scripts.Read(strings.Replace(roots[0], "Card.vue", "card.vue", 1)); found != foldsCase {
			t.Errorf("folding %v: found %v", foldsCase, found)
		}
	}
}

// scannedComponents gives the components' file system the scan it belongs to.
type scannedComponents struct {
	vfs.FS
	scan *rule.Scan
}

func (files scannedComponents) LoadwiseScan() *rule.Scan { return files.scan }

func (files scannedComponents) ReadFileBytes(path string) ([]byte, bool) {
	text, found := files.ReadFile(path)
	return []byte(text), found
}
