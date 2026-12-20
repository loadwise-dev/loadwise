package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func TestMarkupAstroHandoff(t *testing.T) {
	const file = "/repo/index.astro"
	payload := json.RawMessage(`{"mode":"a11y","files":["/repo/index.astro"],"astroSources":{"/repo/index.astro":"<img src='example.jpg'>"}}`)
	request := &protocol.Request{
		Version: protocol.Version, CurrentDirectory: "/repo",
		Scans: []protocol.ScanRequest{{Kind: "markup", Payload: payload}},
	}
	if reply := runReplies(t, request)[1]; reply.Kind != "error" {
		t.Fatalf("missing handoff: %+v", reply)
	}
	for _, test := range []struct {
		document         string
		scanned, skipped int
	}{
		{"null", 0, 1},
		{`{"ast":{"type":"root","children":[]},"diagnostics":[{"severity":1}]}`, 0, 1},
		{`{"ast":{"type":"root","children":[]},"diagnostics":[]}`, 1, 0},
	} {
		request.Documents = []protocol.ParsedDocument{{Kind: "astro", File: file, Document: json.RawMessage(test.document)}}
		reply := runReplies(t, request)[1]
		var result struct {
			ScannedFiles int
			SkippedFiles []protocol.SkippedFile
		}
		if reply.Kind != "scan" || json.Unmarshal(reply.Result, &result) != nil || result.ScannedFiles != test.scanned || len(result.SkippedFiles) != test.skipped {
			t.Errorf("document %s: %+v %s", test.document, reply, reply.Result)
		}
	}
}

func TestMarkupAngularSiblings(t *testing.T) {
	const markup = `<img style="display:none" src="a.png">`
	for _, test := range []struct {
		file     string
		expected int
	}{
		{"page.html", 0},
		{"card.component.html", 1},
		{"panel.html", 1},
	} {
		findings, err := replayGolden(&fixtureGolden{
			Checker: "a11y", Entry: "analyzeTemplateFile", Target: test.file, Cwd: "/exporter",
			Files: map[string]string{
				test.file: markup,
				"a.ts":    strings.Repeat(" ", system.MaxComponentSourceBytes+1),
				"b.ts":    "@Component({ templateUrl: './panel.html', styleUrl: './panel.css' }) class Panel {}",
			},
		})
		if err != nil || len(findings) != test.expected {
			t.Errorf("%s: findings %s, error %v", test.file, findings, err)
		}
	}
}

func TestMarkupAstroUnicodePosition(t *testing.T) {
	const file = "Page.astro"
	findings, err := replayGolden(&fixtureGolden{
		Checker: "a11y", Entry: "analyzeTemplateFile", Target: file,
		Files: map[string]string{file: "\U0001f389\u00e1<img/>"},
		Policy: map[string]json.RawMessage{
			"astroDocument": json.RawMessage(`{"ast":{"type":"root","children":[{"type":"element","name":"img","position":{"start":{"line":1,"column":4}}}]},"diagnostics":[]}`),
		},
	})
	if err != nil || len(findings) != 1 || !strings.Contains(string(findings[0]), `"ruleId":"a11y-img-missing-alt"`) {
		t.Fatalf("findings %s, error %v", findings, err)
	}
}
