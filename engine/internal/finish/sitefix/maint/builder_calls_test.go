package maint

import (
	"bufio"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type builderEdit struct {
	Start, End int
	Text       string
}

type builderResult struct {
	Edits          []builderEdit
	Note           string
	RequiresReview bool
}

// builderCall is one builder call of the TypeScript fix tests: the input and what the TypeScript builder returned (no
// Want for a refused fix). Offsets are bytes.
type builderCall struct {
	Test, Rule, File, Source, Kind string
	Start, End                     int
	Finding                        json.RawMessage
	// Files are the other project files the fix depends on.
	Files map[string]string
	Want  *builderResult
}

// node is the parsed node of the recorded span, preferring the recorded kind where several share it.
func (c builderCall) node(file *sitefix.File) *ast.Node {
	if file.Source == nil || c.Kind == "" {
		return nil
	}
	var found *ast.Node
	visit := func(node *ast.Node) {
		sameSpan := scanner.GetTokenPosOfNode(node, file.Source, false) == c.Start && node.End() == c.End
		if sameSpan && (found == nil || strings.TrimPrefix(node.Kind.String(), "Kind") == c.Kind) {
			found = node
		}
	}
	visit(file.Source.AsNode())
	tsx.ForEachDescendant(file.Source.AsNode(), visit)
	if found == nil {
		return sitefix.NodeAt(file, c.Start)
	}
	return found
}

// applied is the source after the edits; edits at one offset keep their order.
func editedText(text string, edits []builderEdit) string {
	sorted := slices.Clone(edits)
	slices.SortStableFunc(sorted, func(left, right builderEdit) int { return left.Start - right.Start })
	var result strings.Builder
	position := 0
	for _, edit := range sorted {
		result.WriteString(text[position:edit.Start] + edit.Text)
		position = edit.End
	}
	return result.String() + text[position:]
}

func (c builderCall) run(t *testing.T) *builderResult {
	t.Helper()
	folder := t.TempDir()
	files := map[string]string{c.File: c.Source}
	maps.Copy(files, c.Files)
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loader := newDiskLoader(folder)
	file := loader.Load(c.File)
	finding, err := jsv.Parse(string(c.Finding))
	if err != nil {
		t.Fatal(err)
	}
	build := newRun(loader, Options{Project: diskProject{root: folder}, FS: osvfs.FS(), ProjectFiles: []string{c.File}}).registry()[c.Rule]
	result := build(sitefix.Input{
		Finding: finding.(*jsv.Object), Node: c.node(file), File: file, Offset: c.Start, Load: loader,
	})
	if result == nil {
		return nil
	}
	sourcetest.CheckAutomaticFix(t, file, loader, result)
	edits := result.Edits
	for _, target := range result.Targets {
		edits = append(edits, target.Edits...)
	}
	got := &builderResult{Note: result.Note, RequiresReview: result.RequiresReview}
	for _, edit := range edits {
		got.Edits = append(got.Edits, builderEdit{edit.Start, edit.End, edit.NewText})
	}
	return got
}

func TestMaintainabilityBuilderCallsEqualTypescriptTests(t *testing.T) {
	recorded, err := os.Open("testdata/builder_calls.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer recorded.Close()
	lines := bufio.NewScanner(recorded)
	lines.Buffer(nil, 1<<24)
	for lines.Scan() {
		var call builderCall
		if err := json.Unmarshal(lines.Bytes(), &call); err != nil {
			t.Fatal(err)
		}
		got := call.run(t)
		switch {
		case (got == nil) != (call.Want == nil):
			t.Errorf("%s %s\n%s\noffered %v, want %v", call.Test, call.Rule, call.Source, got != nil, call.Want != nil)
		case got == nil:
		case editedText(call.Source, got.Edits) != editedText(call.Source, call.Want.Edits), got.Note != call.Want.Note,
			got.RequiresReview != call.Want.RequiresReview:
			t.Errorf("%s %s\n got %q %q %v\nwant %q %q %v", call.Test, call.Rule, editedText(call.Source, got.Edits), got.Note,
				got.RequiresReview, editedText(call.Source, call.Want.Edits), call.Want.Note, call.Want.RequiresReview)
		}
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
}
