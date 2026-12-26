package analysis

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestCopiesInSeparateVersionsAreContextual(t *testing.T) {
	const source = "export function send(input: string) {\n const text = input.trim();\n const parts = text.split(',').map((part) => part.trim());\n const kept = parts.filter((part) => part.length > 2);\n return kept.join('-').toUpperCase() + text;\n}\n"
	for _, test := range []struct {
		name  string
		files []string
		want  bool
	}{
		{"version folders", []string{"nodes/Slack/V1/SlackV1.node.ts", "nodes/Slack/V2/SlackV2.node.ts"}, true},
		{"version in the file name", []string{"flows/post.workflow.v1.0.6.ts", "flows/post.workflow.v1.0.7.ts", "flows/post.workflow.v1.1.0.ts"}, true},
		{"version glued to a name", []string{"packages/sheets/index.ts", "packages/sheetsv2/index.ts"}, false},
		{"only one copy is versioned", []string{"src/form.ts", "src/v2/form.ts"}, false},
		{"same version", []string{"core/v3/reader.ts", "core/v3/writer.ts"}, false},
		{"a second copy inside one version", []string{"api/v1/a.ts", "api/v1/b.ts", "api/v2/a.ts"}, false},
		{"a copy outside the versions", []string{"api/v1/a.ts", "api/v2/a.ts", "lib/a.ts"}, false},
		{"tests", []string{"e2e/api/v1/limits.spec.ts", "e2e/api/v2/limits.spec.ts"}, false},
	} {
		index := CreateDuplicateIndexOn(vfstest.FromMap(map[string]string{}, true))
		for _, file := range test.files {
			index.Add(parseSource(source), file)
		}
		findings := index.Findings()
		if len(findings) != 1 {
			t.Errorf("%s: %d findings, want 1", test.name, len(findings))
			continue
		}
		if reason := findings[0].String("contextualReason"); (reason != "") != test.want {
			t.Errorf("%s: reason %q, want one: %v", test.name, reason, test.want)
		}
	}
}

func TestFilesNamedAfterTheirVersion(t *testing.T) {
	first, version := withoutVersion("schemas/actor/v1.ts")
	second, other := withoutVersion("schemas/actor/v2.ts")
	if first != second || version != "v1" || other != "v2" {
		t.Errorf("got %q %q and %q %q", first, version, second, other)
	}
	if path, version := withoutVersion("schemas/actor/v1-helpers.ts"); path != "schemas/actor/v1-helpers.ts" || version != "" {
		t.Errorf("got %q %q", path, version)
	}
}
