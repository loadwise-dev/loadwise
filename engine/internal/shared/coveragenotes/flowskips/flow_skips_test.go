package flowskips

import (
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type recordedNote struct{ key, line string }

type recorder struct{ notes []recordedNote }

func (r *recorder) Note(line string) { r.notes = append(r.notes, recordedNote{"", line}) }
func (r *recorder) NoteOnce(key string, line string) {
	r.notes = append(r.notes, recordedNote{key, line})
}

func describeAs(file string) func(index int) UnparsedNote {
	return func(index int) UnparsedNote { return UnparsedFileNote(file, "reason") }
}

func TestReportedTestLocationStaysInsideScannedFolder(t *testing.T) {
	environment := &Environment{
		CurrentDirectory: "/work/app",
		FS: vfstest.FromMap(map[string]string{
			"/work/tests/lib/package.json": "{}",
			"/work/tests/lib/src/view.js":  "const x = (;",
		}, false),
	}
	for _, reported := range []string{"../tests/lib/src/view.js", `..\tests\lib\src\view.js`} {
		if environment.InTestLocation("/work/tests/lib/src/view.js", reported) {
			t.Errorf("outside path %q classified by the parent of its package", reported)
		}
	}
}

func TestRecordUnparsedFile(t *testing.T) {
	environment := &Environment{
		CurrentDirectory: "/repo",
		FS: vfstest.FromMap(map[string]string{
			"/repo/package.json":            "{}",
			"/repo/flow.js":                 "// @flow\nopaque type Id = string;\n",
			"/repo/mixed.js":                "/* @flow */\nopaque type Id = string;\nconst x = (;\n",
			"/repo/plain.js":                "const x = (;\n",
			"/repo/src/tests/case.ts":       "x",
			"/repo/src/index.ts":            "x",
			"/repo/flowproject/.flowconfig": "",
			"/repo/flowproject/a.js":        "type T = ?string;",
		}, true),
	}
	sink := &recorder{}
	skipped := &coveragenotes.SkippedFiles{}
	flowLine := []SyntaxFailure{{Code: 1, Line: 1}}
	RecordUnparsedFile(environment, sink, skipped, UnparsedFile{Filename: "/repo/flow.js", Failures: flowLine, Describe: describeAs("flow.js")})
	RecordUnparsedFile(environment, sink, skipped, UnparsedFile{Filename: "/repo/mixed.js", Failures: []SyntaxFailure{{Code: 1, Line: 1}, {Code: 2, Line: 2}}, Describe: describeAs("mixed.js")})
	RecordUnparsedFile(environment, sink, skipped, UnparsedFile{Filename: "/repo/plain.js", Failures: []SyntaxFailure{{Code: 1005, Line: 0}}, Describe: describeAs("plain.js")})
	RecordUnparsedFile(environment, sink, skipped, UnparsedFile{Filename: "/repo/src/tests/case.ts", Failures: []SyntaxFailure{{Code: 1005, Line: 0}}, Describe: describeAs("src/tests/case.ts")})
	RecordUnparsedFile(environment, sink, skipped, UnparsedFile{Filename: "/repo/flowproject/a.js", Failures: []SyntaxFailure{{Code: 1109, Line: 0}}, Describe: describeAs("flowproject/a.js")})
	if FlowSkipCount(skipped) != 1 {
		t.Fatalf("flow skips %d, want 1 (only flow.js: a failure no pragma line explains is ordinary, even under a .flowconfig)", FlowSkipCount(skipped))
	}
	files := []string{}
	for _, entry := range skipped.Entries {
		files = append(files, entry.File)
	}
	if !reflect.DeepEqual(files, []string{"flow.js", "mixed.js", "plain.js", "flowproject/a.js"}) {
		t.Fatalf("listed %v", files)
	}
	wantNotes := []recordedNote{
		{"", "Note: reason Skipped that file, which does not parse."},
		{"", "Note: reason Skipped that file, which does not parse."},
		{`["unparsed test file","src/tests/case.ts","reason"]`, "Note: reason Skipped that file, which does not parse."},
		{"", "Note: reason Skipped that file, which does not parse."},
	}
	if !reflect.DeepEqual(sink.notes, wantNotes) {
		t.Fatalf("notes %+v", sink.notes)
	}
	sink.notes = nil
	NoteFlowSkips(sink, skipped)
	NoteFlowSkips(sink, skipped)
	if len(sink.notes) != 1 || sink.notes[0].line != "Note: 1 Flow-typed file was skipped: Flow syntax is not supported. The JSON report lists them in skippedFiles." {
		t.Fatalf("flow note %+v", sink.notes)
	}
}

func TestRecordUnparsedFileLeavesOutBuiltBundles(t *testing.T) {
	longLine := "!function(){" + strings.Repeat("var a=1;", 2000) + "}()"
	environment := &Environment{
		CurrentDirectory: "/repo",
		FS: vfstest.FromMap(map[string]string{
			"/repo/public/js/build/app.js":   "x(;\n",
			"/repo/public/js/dist/all.js":    "x(;\n",
			"/repo/public/vendor/pkg/app.js": "x(;\n",
			"/repo/assets/bundle.js":         "/* banner */\n" + longLine + "\n" + longLine + "(;\n",
			"/repo/src/broken.js":            "const x = (;\n",
			"/repo/src/build/broken.js":      "const x = (;\n",
		}, true),
	}
	sink := &recorder{}
	skipped := &coveragenotes.SkippedFiles{}
	for _, file := range []string{"public/js/build/app.js", "public/js/dist/all.js", "public/vendor/pkg/app.js", "assets/bundle.js", "src/broken.js", "src/build/broken.js"} {
		RecordUnparsedFile(environment, sink, skipped, UnparsedFile{Filename: "/repo/" + file, Failures: []SyntaxFailure{{Code: 1109, Line: 0}}, Describe: describeAs(file)})
	}
	// A file Loadwise refused stays listed, however long its lines.
	RecordUnparsedFile(environment, sink, skipped, UnparsedFile{Filename: "/repo/src/deep.js", Failures: []SyntaxFailure{{Code: 100_001, Line: 0}}, Describe: describeAs("src/deep.js")})
	files := []string{}
	for _, entry := range skipped.Entries {
		files = append(files, entry.File)
	}
	// A hand-written file that does not parse is still listed, even in a folder named build outside a web root.
	if !reflect.DeepEqual(files, []string{"src/broken.js", "src/build/broken.js", "src/deep.js"}) {
		t.Fatalf("listed %v", files)
	}
	if len(sink.notes) != 3 {
		t.Fatalf("notes %+v", sink.notes)
	}
}

func TestUnparsedFileNotePlacesTheFailureByTheRelativePath(t *testing.T) {
	for _, reason := range []string{"C:/repo/src/a(1).ts(2,7) ':' expected. (TS1005)", "/repo/src/a(1).ts(2,7) ':' expected. (TS1005)"} {
		noted := UnparsedFileNote("src/a(1).ts", reason)
		if noted.Note != "src/a(1).ts:2:7 ':' expected. (TS1005) Skipped that file, which does not parse." || noted.Skipped.Reason != reason {
			t.Errorf("%q is noted as %+v", reason, noted)
		}
	}
}
