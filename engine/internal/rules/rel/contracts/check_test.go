package contracts

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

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

func TestCheckLeavesUnportedComparersToNode(t *testing.T) {
	cases := map[string]struct {
		files   map[string]string
		changed string
	}{
		"NestJS DTO": {map[string]string{"src/users.controller.ts": "export class UsersController {}\n"}, "src/other.ts"},
		"tRPC":       {map[string]string{"src/router.ts": "import { initTRPC } from '@trpc/server';\n"}, "src/other.ts"},
		"Protobuf":   {map[string]string{"api.proto": "syntax = \"proto3\";\n"}, "api.proto"},
		"OpenAPI":    {map[string]string{"openapi.yaml": "openapi: 3.0.0\npaths: {}\n"}, "src/other.ts"},
	}
	for name, project := range cases {
		t.Run(name, func(t *testing.T) {
			directory := committedProject(t, project.files)
			writeFiles(t, directory, map[string]string{project.changed: "// changed\n"})
			if _, err := Check(directory, "HEAD", everyFile); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("error: %v", err)
			}
		})
	}
}
