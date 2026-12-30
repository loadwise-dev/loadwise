package contracts

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestRecordChangesRetainsUntrackedFilesInDiskOrder(t *testing.T) {
	const diff = "D\x00a.ts\x00D\x00b.ts\x00M\x00c.ts\x00D\x00d.ts\x00D\x00e.ts\x00"
	const untracked = "d.ts\x00f.ts\x00a.ts\x00"
	run := &comparisonRun{}
	run.recordChanges(diff, untracked)
	if !slices.Equal(run.changedOrder, []string{"c.ts", "d.ts", "f.ts", "a.ts"}) {
		t.Errorf("unexpected changes %q", run.changedOrder)
	}
	if !slices.Equal(run.deletedOrder, []string{"b.ts", "e.ts"}) || len(run.deleted) != 2 {
		t.Errorf("unexpected deletions %q", run.deletedOrder)
	}
}

func TestFormatFilesPreserveProjectThenDeletionOrder(t *testing.T) {
	run := comparisonRun{
		deletedOrder: []string{"a.ts", "removed.proto", "removed.ts", "removed.ts"},
		includes:     func(file string) bool { return file != "ignored.ts" },
	}
	files := []string{"b.ts", "misc.md", "ignored.ts", "a.ts", "b.ts"}
	if got := run.filesOfFormat(".ts", []string{"a.ts"}, files); !slices.Equal(got, []string{"b.ts", "a.ts", "removed.ts"}) {
		t.Errorf("unexpected file order %q", got)
	}
	if got := run.filesOfFormat(".proto", []string{"a.ts"}, files); len(got) != 0 {
		t.Errorf("unselected format yielded files %q", got)
	}
}

func BenchmarkContractFormatFiles(b *testing.B) {
	const unrelatedFiles = 8192
	files := make([]string, unrelatedFiles)
	for index := range files {
		files[index] = strconv.Itoa(index) + ".ts"
	}
	files = append(files, "first.proto", "second.proto")
	run := comparisonRun{includes: everyFile, deletedOrder: []string{"old.proto"}}
	b.ReportAllocs()
	for b.Loop() {
		if len(run.filesOfFormat(".proto", run.deletedOrder, files)) != 3 {
			b.Fatal("expected both project files and the deleted file")
		}
	}
}

func writeFiles(t *testing.T, directory string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func committedProject(t *testing.T, files map[string]string) string {
	t.Helper()
	// Git and EvalSymlinks report long names, which a temporary folder may not have.
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, directory, files)
	for _, args := range [][]string{{"init", "-q"}, {"config", "core.autocrlf", "false"}, {"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "init"}} {
		command := exec.Command("git", args...)
		command.Dir = directory
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, output)
		}
	}
	return directory
}

func everyFile(string) bool { return true }

func TestGraphqlSkipsClientDocumentsButReportsMalformedSchemas(t *testing.T) {
	const schema = "type Query { id: ID }"
	directory := committedProject(t, map[string]string{
		"truncated.graphql": schema,
		"typo.gql":          schema,
		"shorthand.gql":     "{ id }",
		"operations.gql":    "query A { id }",
		"fields.graphql":    "fragment Fields on Query { id }",
	})
	writeFiles(t, directory, map[string]string{
		"truncated.graphql": schema + "\nextend",
		"typo.gql":          "tyep Query { id: ID }",
		"shorthand.gql":     "# Request\n{ id @skip(if: true) }",
		"operations.gql":    "mutation A { save } subscription B { changed }",
		"fields.graphql":    "fragment Fields on Query { id @include(if: true) }",
	})
	report, err := Check(directory, "HEAD", everyFile)
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(report.Stderr, "\n")
	if !report.Incomplete || len(report.Findings) != 0 || len(report.Stderr) != 2 ||
		!strings.Contains(notes, "truncated.graphql") || !strings.Contains(notes, "typo.gql") {
		t.Fatalf("expected only the two malformed schemas to be incomplete, got %+v", report)
	}
}

const (
	oldOpenAPI = `{"openapi":"3.0.0","info":{"title":"t","version":"1"},"paths":{"/a":{"get":{"responses":{"200":{"description":"ok","content":{"application/json":{"schema":{"$ref":"#/components/schemas/A"}}}}}}},"/b":{"post":{"requestBody":{"content":{"application/json":{"schema":{"$ref":"./schemas.json#/B"}}}},"responses":{"200":{"description":"ok"}}}}},"components":{"schemas":{"A":{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"}}}}}}
`
	oldReferenced = `{"B":{"type":"object","properties":{"x":{"type":"string"}}}}
`
)

// The expected findings are those `loadwise check --uncommitted --json` of the Node CLI reports for these files.
func TestCheckMatchesRecordedContractFindings(t *testing.T) {
	directory := committedProject(t, map[string]string{
		"api/openapi.json": oldOpenAPI, "api/schemas.json": oldReferenced,
		"api/schema.graphql": "type Query {\n  me: String\n  you: String\n}\n", "api/op.graphql": "query Q { me }\n",
		"src/a.ts": "export const a = 1;\n",
	})
	writeFiles(t, directory, map[string]string{
		"api/openapi.json":   strings.Replace(oldOpenAPI, `,"name":{"type":"string"}`, "", 1),
		"api/schemas.json":   `{"B":{"type":"object","required":["x"],"properties":{"x":{"type":"string"}}}}` + "\n",
		"api/schema.graphql": "type Query {\n  me: String\n}\n", "api/op.graphql": "query Q { you }\n",
		"src/a.ts": "export const a = 2;\n",
	})
	report, err := Check(directory, "HEAD", everyFile)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, finding := range report.Findings {
		marshalled, err := finding.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		found = append(found, string(marshalled))
	}
	wanted := []string{
		`"ruleId":"api-removed-field"`, `"column":431`, `"file":"api/openapi.json"`,
		`"ruleId":"api-required-input"`, `"column":58`, `"file":"api/schemas.json"`,
		`"ruleId":"api-removed-operation"`, `"line":3`, `"file":"api/schema.graphql"`,
	}
	if len(found) != 3 {
		t.Fatalf("findings: %v", found)
	}
	for index, part := range wanted {
		if !strings.Contains(found[index/3], part) {
			t.Errorf("finding %d lacks %s: %s", index/3, part, found[index/3])
		}
	}
	// The four changed files outside OpenAPI entries (schemas.json among them) and the one entry.
	if report.ScannedFiles != 5 || report.Incomplete || len(report.Stderr) != 0 {
		t.Errorf("report: %d compared, incomplete %v, stderr %v", report.ScannedFiles, report.Incomplete, report.Stderr)
	}
}

func TestCheckReportsAnUnresolvedReference(t *testing.T) {
	entry := strings.Replace(oldOpenAPI, "./schemas.json#/B", "./missing.json#/B", 1)
	directory := committedProject(t, map[string]string{"openapi.json": entry})
	writeFiles(t, directory, map[string]string{"openapi.json": entry + "\n"})
	report, err := Check(directory, "HEAD", everyFile)
	if err != nil {
		t.Fatal(err)
	}
	wanted := []string{`Skipped openapi.json: incomplete OpenAPI comparison: cannot resolve openapi.json refers to "./missing.json#/B" in the comparison base; openapi.json refers to "./missing.json#/B" in the working tree`}
	if !report.Incomplete || !slices.Equal(report.Stderr, wanted) {
		t.Errorf("incomplete %v, stderr %q", report.Incomplete, report.Stderr)
	}
}
