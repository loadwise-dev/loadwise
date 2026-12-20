package coreautofocustemplate

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// Mirrors the oversized HTML case in test/accessibility/html-source.test.ts: findings after a removed data island keep
// the line and column they have in the file.
func TestOversizedHTMLFindingsKeepTheirPositions(t *testing.T) {
	html := strings.Join([]string{
		"<!doctype html>",
		`<html lang="en"><head><title>Onboarding</title></head><body>`,
		`<img src="before.png">`,
		`<script type="application/json" id="data">{"pages":"` + strings.Repeat("a", 1<<20) + `"}</script>`,
		`<script>const data = JSON.parse(document.getElementById("data").textContent);</script>`,
		`  <img src="after.png">`,
		`<script type="application/ld+json">`,
		`{"name":"` + strings.Repeat("b", 4096) + `",`,
		`"x":1}</script><img src="same-line.png">`,
		"</body></html>",
		"",
	}, "\n")
	file := "/site/onboarding.html"
	fileSystem := vfstest.FromMap(map[string]any{file: &fstest.MapFile{Data: []byte(html)}}, true)
	source, err := system.ReadHTMLSource(fileSystem, file)
	if err != nil {
		t.Fatal(err)
	}
	findings, skip := AnalyzeTemplateFile(fileSystem, file, source, nil)
	if skip != "" {
		t.Fatalf("skipped: %s", skip)
	}
	var got []string
	for _, finding := range findings {
		got = append(got, fmt.Sprintf("%s@%d:%d", finding.RuleID(), finding.Line(), finding.Column()))
	}
	var want []string
	for _, needle := range []string{`<img src="before.png"`, `<img src="after.png"`, `<img src="same-line.png"`} {
		offset := strings.Index(html, needle)
		before := html[:offset]
		line := strings.Count(before, "\n") + 1
		column := offset - strings.LastIndex(before, "\n")
		want = append(want, fmt.Sprintf("a11y-img-missing-alt@%d:%d", line, column))
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("findings = %v, want %v", got, want)
	}
}
