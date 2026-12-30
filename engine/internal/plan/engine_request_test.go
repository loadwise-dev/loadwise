package plan

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func TestEngineJobMatchesDumpAndOwnsPaths(t *testing.T) {
	empty := (&programJob{settings: "{}"}).engineJob()
	if empty.Roots == nil || empty.Inputs == nil || empty.WorkspacePackages == nil || empty.VirtualScripts == nil {
		t.Fatal("empty lists must match the arrays in the dump")
	}
	job := &programJob{
		index: 3, config: "tsconfig.json", settings: `{"strict":true,"paths":{"app":["src"]}}`,
		roots: []string{"root.ts"}, inputs: []string{"input.ts"},
		workspacePackages: [][2]string{{"pkg", "directory"}}, virtualScripts: [][2]string{{"script", "text"}},
		sharesLibs: true, recordsSchemaToolingFiles: true, enablesSchemaTooling: true, recordsEmails: true, sourceBytes: 20,
	}
	writer := &jsonWriter{}
	writeJob(writer, job)
	var dumped protocol.Job
	if err := json.Unmarshal([]byte(writer.String()), &dumped); err != nil {
		t.Fatal(err)
	}
	local := job.engineJob()
	if !reflect.DeepEqual(local, dumped) {
		t.Fatalf("local job %+v differs from dumped job %+v", local, dumped)
	}
	local.Roots[0], local.Inputs[0], local.WorkspacePackages[0][1] = "", "", ""
	if !reflect.DeepEqual(job.engineJob(), dumped) {
		t.Fatal("normalizing engine paths mutated the planner's job")
	}
}

func TestScanEnvelopeMatchesDump(t *testing.T) {
	origin := scanOrigin{cwd: "project", packageRoot: "package", getenv: func(string) string { return "one,two" }}
	request := origin.request("maint", func(writer *jsonWriter) { writer.raw(`{"root":"project"}`) })
	var dumped protocol.Request
	if err := json.Unmarshal([]byte(dumpScan(request)), &dumped); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(request, &dumped) {
		t.Fatalf("local scan %+v differs from dump %+v", request, dumped)
	}
}
