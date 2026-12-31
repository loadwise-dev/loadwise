package maint

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

type recordedEdit struct {
	Start, End int
	Text       string
}

// recordedHelpers is testdata/helpers/cases.json, what the TypeScript helpers returned. The sources are ASCII, so their
// offsets are byte offsets too.
type recordedHelpers struct {
	BooleanReturns []struct {
		File, Source string
		Edits        []recordedEdit
	}
	JoinedLines []struct {
		Source string
		Joined *string
	}
	Comments []struct {
		Source string
		Found  bool
	}
	Extractions []struct {
		Source string
		Edits  []recordedEdit
	}
	StatementExtractions []struct {
		File, Source  string
		PaddingLength int
		Statements    [][]recordedEdit
	}
	Scope struct {
		Source    string
		OwnNames  []string
		Receivers []string
	}
	Flows []struct {
		Source   string
		Found    bool
		Returned *string
	}
	Rewrites []struct {
		File, Source, Rewritten string
		Accepted                bool
	}
}

func loadRecordedHelpers(t *testing.T) recordedHelpers {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("testdata", "helpers", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded recordedHelpers
	if err := json.Unmarshal(text, &recorded); err != nil {
		t.Fatal(err)
	}
	return recorded
}

// helperFile parses source under a rooted name, which the isolated type check needs.
func helperFile(name string, source string) *sitefix.File {
	absolute := path.Join("/helpers", name)
	parsed := sitefix.Parse(absolute, source, sitefix.ScriptKindOf(name))
	return sitefix.NewFile(name, absolute, source, parsed)
}

func checkEdits(t *testing.T, source string, got []sitefix.Edit, want []recordedEdit) {
	t.Helper()
	converted := []recordedEdit{}
	for _, edit := range got {
		converted = append(converted, recordedEdit{edit.Start, edit.End, edit.NewText})
	}
	gotText, _ := json.Marshal(converted)
	if want == nil {
		want = []recordedEdit{}
	}
	wantText, _ := json.Marshal(want)
	if string(gotText) != string(wantText) {
		t.Errorf("%q\n got: %s\nwant: %s", source, gotText, wantText)
	}
}

func TestHelpersMatchTypeScript(t *testing.T) {
	recorded := loadRecordedHelpers(t)
	for _, recording := range recorded.BooleanReturns {
		function := helperFile(recording.File, recording.Source).Source.Statements.Nodes[0]
		var edits []sitefix.Edit
		for _, edit := range booleanGuardReturns(function.Body(), function) {
			edits = append(edits, edit.Edit)
		}
		checkEdits(t, recording.Source, edits, recording.Edits)
	}
	for _, recording := range recorded.JoinedLines {
		parsed := sitefix.Parse("/helpers/sample.ts", recording.Source, core.ScriptKindTS)
		joined, ok := singleLine(recording.Source, parsed.Statements.Nodes[0])
		if ok != (recording.Joined != nil) || (ok && joined != *recording.Joined) {
			t.Errorf("singleLine(%q) = %q, %t", recording.Source, joined, ok)
		}
	}
	for _, recording := range recorded.Comments {
		if found := hasCommentBetween(recording.Source, 0, len(recording.Source)); found != recording.Found {
			t.Errorf("hasCommentBetween(%q) = %t", recording.Source, found)
		}
	}
}

func TestExtractionMatchesTypeScript(t *testing.T) {
	recorded := loadRecordedHelpers(t)
	builds := newRun(nil, Options{})
	for _, recording := range recorded.Extractions {
		file := helperFile("select.ts", recording.Source)
		function := file.Source.Statements.Nodes[0]
		statement := function.Body().Statements()[1]
		var edits []sitefix.Edit
		if draft := builds.extractionEdit(statement, function, file); draft != nil {
			edits = draft.edits
		}
		checkEdits(t, recording.Source, edits, recording.Edits)
	}
	for _, recording := range recorded.Flows {
		file := helperFile("total.ts", recording.Source)
		function := file.Source.Statements.Nodes[0]
		statement := function.Body().Statements()[1]
		flow, found := dataFlowOf(statement, function, builds.originalChecker(file.Source))
		returned := ""
		if flow.returned != nil {
			returned = flow.returned.symbol.Name
		}
		wanted := ""
		if recording.Returned != nil {
			wanted = *recording.Returned
		}
		if found != recording.Found || returned != wanted {
			t.Errorf("dataFlowOf(%q) = %t %q, want %t %q", recording.Source, found, returned, recording.Found, wanted)
		}
	}
}

func TestStatementExtractionMatchesTypeScript(t *testing.T) {
	builds := newRun(nil, Options{})
	for _, recording := range loadRecordedHelpers(t).StatementExtractions {
		source := strings.Replace(recording.Source, "<<PADDING>>", strings.Repeat(" ", recording.PaddingLength), 1)
		file := helperFile(recording.File, source)
		var function *ast.Node
		for _, statement := range file.Source.Statements.Nodes {
			if functionWithBody(statement) {
				function = statement
				break
			}
		}
		statements := ownStatements(function)
		if len(statements) != len(recording.Statements) {
			t.Fatalf("%s: %d statements, want %d", recording.File, len(statements), len(recording.Statements))
		}
		for index, statement := range statements {
			var edits []sitefix.Edit
			if draft := builds.extractionEdit(statement, function, file); draft != nil {
				edits = draft.edits
			}
			checkEdits(t, recording.File, edits, recording.Statements[index])
		}
	}
}

func TestOwnScopeMatchesTypeScript(t *testing.T) {
	recorded := loadRecordedHelpers(t).Scope
	blocks := helperFile("scope.ts", recorded.Source).Source.Statements.Nodes
	var names []string
	forOwnNodes(blocks[0], func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			return false
		}
		if ast.IsIdentifier(node) {
			names = append(names, node.Text())
		}
		return true
	})
	if !slices.Equal(names, recorded.OwnNames) {
		t.Errorf("own names %q, want %q", names, recorded.OwnNames)
	}
	uses := map[receiverKind]string{receiverNone: "none", receiverThis: "this", receiverBlocked: "blocked"}
	for index, block := range blocks {
		if use := uses[receiverUse(block)]; use != recorded.Receivers[index] {
			t.Errorf("block %d receiver %q, want %q", index, use, recorded.Receivers[index])
		}
	}
}

// Two files named same.ts whose library lookups repeat must not see each other's sources.
func TestIsolatedRewriteCheckMatchesTypeScript(t *testing.T) {
	builds := newRun(nil, Options{})
	files := map[*ast.SourceFile]bool{}
	var checked *sitefix.File
	for _, recording := range loadRecordedHelpers(t).Rewrites {
		if checked == nil || checked.Text != recording.Source {
			checked = helperFile(recording.File, recording.Source)
			files[checked.Source] = true
		}
		if accepted := builds.typeChecksAsBefore(checked, recording.Rewritten); accepted != recording.Accepted {
			t.Errorf("typeChecksAsBefore(%s, %q) = %t", recording.File, recording.Rewritten, accepted)
		}
	}
	if len(files) != 2 {
		t.Fatalf("checked %d files, want 2", len(files))
	}
}

func TestHelperDeclarationHunkLimit(t *testing.T) {
	for _, newline := range []string{"\n", "\r\n"} {
		// The header, closing brace and separation consume four lines of a 14-line hunk.
		for _, bodyLines := range []int{10, 11} {
			statement := "if (flag) {" + newline + strings.Repeat("  act()"+newline, bodyLines-2) + "}"
			file := helperFile("sample.ts", "function run() {"+newline+statement+newline+"}")
			function := file.Source.Statements.Nodes[0]
			if got := fitsHelperDeclaration(ownStatements(function)[0]); got != (bodyLines == 10) {
				t.Errorf("body of %d lines with %q separator: fits = %v", bodyLines, newline, got)
			}
		}
	}
}
