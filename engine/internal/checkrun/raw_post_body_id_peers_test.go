package checkrun

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestRawPostBodyProofOnlyIDParity(t *testing.T) {
	// The hidden PUT parse consumes the first ID on this physical line.
	// POST must keep the second ID even when only its proof runs by default.
	const route = "app/messages/route.ts"
	const source = `export async function PUT(request: Request) { return JSON.parse(await request.text()); } export async function POST(request: Request) { return JSON.parse(await request.text()); }`
	project := writeProject(t, map[string]string{
		"package.json":  `{"private":true,"dependencies":{"next":"16.0.0"}}`,
		"tsconfig.json": `{"compilerOptions":{"target":"ES2022","module":"ESNext","types":[],"lib":["ES2022","DOM"]}}`,
		route:           source,
	})
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	env := modeEnvironment(t.TempDir())
	getenv := func(name string) string {
		if name == "LOADWISE_INTERNAL_RUN_HIDDEN_RULES" {
			return ""
		}
		return env(name)
	}
	type finding struct {
		File, RuleID, ID, Confidence, ConfidenceReason, ContextualReason string
		Line, Column                                                     int
	}
	collect := func(extra ...string) map[int]finding {
		t.Helper()
		args := append([]string{"check", "--only", "rel", "--json"}, extra...)
		result, err := Run(Options{Cwd: project, Argv: args, PackageRoot: packageRoot, Getenv: getenv})
		if err != nil {
			t.Fatal(err)
		}
		var report struct {
			Reliability struct {
				Findings             []finding
				SkippedUnprovenRules bool
			}
		}
		if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
			t.Fatalf("%v: %s", err, result.Stderr)
		}
		if report.Reliability.SkippedUnprovenRules != (len(extra) == 0) {
			t.Fatalf("unexpected proof-only mode for %v: %s", args, result.Stderr)
		}
		parses := map[int]finding{}
		for _, item := range report.Reliability.Findings {
			if item.RuleID != "json-parse-unguarded" {
				continue
			}
			if item.File != route || item.Line != 1 || item.ID == "" || parses[item.Column].ID != "" {
				t.Fatalf("unexpected parse for %v: %+v", args, item)
			}
			parses[item.Column] = item
		}
		return parses
	}
	defaults := collect()
	full := collect("--all-findings")
	putColumn := strings.Index(source, "JSON.parse") + 1
	postColumn := strings.LastIndex(source, "JSON.parse") + 1
	put, post := full[putColumn], full[postColumn]
	if len(full) != 2 || put.ID == "" || post.ID != put.ID+"-2" ||
		post.Confidence != "confirmed" || post.ConfidenceReason != evidence.RawPostBody || post.ContextualReason != "" {
		t.Fatalf("expected two same-line parses with POST confirmed second: %+v", full)
	}
	if len(defaults) != 1 || defaults[postColumn] != post {
		t.Fatalf("expected only the POST parse with its full-report ID: default=%+v full=%+v", defaults, full)
	}
}
