package integrity

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

// project is a folder of files whose fixes a test builds with one registry, as one run does.
type project struct {
	folder   string
	registry sitefix.Registry
}

func newProject(t *testing.T, files map[string]string) *project {
	t.Helper()
	built := &project{folder: t.TempDir(), registry: Builders()}
	for name, text := range files {
		built.write(t, name, text)
	}
	return built
}

func (p *project) write(t *testing.T, name string, text string) {
	t.Helper()
	target := filepath.Join(p.folder, name)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// build runs the builder of a rule on the finding at the first occurrence of marker in the file.
func (p *project) build(t *testing.T, ruleID string, name string, marker string, members ...jsv.Member) *sitefix.Result {
	t.Helper()
	loader := sourcetest.NewDiskLoader(p.folder)
	file := loader.Load(name)
	offset := strings.Index(file.Text, marker)
	if offset < 0 {
		t.Fatalf("%s does not hold %q", name, marker)
	}
	finding := jsv.NewObject(append([]jsv.Member{{Key: "file", Value: name}, {Key: "message", Value: ""}}, members...)...)
	return p.registry[ruleID](sitefix.Input{
		Finding: finding, Node: sitefix.NodeAt(file, offset), File: file, Offset: offset, Load: loader,
	})
}

// applied is the text after the edits; edits at one offset keep their order.
func applied(text string, edits []sitefix.Edit) string {
	sorted := slices.Clone(edits)
	slices.SortStableFunc(sorted, func(left, right sitefix.Edit) int { return left.Start - right.Start })
	var result strings.Builder
	position := 0
	for _, edit := range sorted {
		result.WriteString(text[position:edit.Start] + edit.NewText)
		position = edit.End
	}
	return result.String() + text[position:]
}

func wantText(t *testing.T, text string, fix *sitefix.Result, want string) {
	t.Helper()
	if fix == nil {
		t.Fatal("no fix was built")
	}
	if got := applied(text, fix.Edits); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestDrizzleImportGoesBelowThePreamble(t *testing.T) {
	line := "import { eq } from 'drizzle-orm';"
	for preamble, want := range map[string]string{
		"#!/usr/bin/env node\n": "#!/usr/bin/env node\n" + line + "\n",
		"\uFEFF":                "\uFEFF" + line + "\n",
		"'use strict';\n":       "'use strict';\n" + line + "\n",
	} {
		text := preamble + "run();\n"
		file := sitefix.NewFile("a.ts", "/a.ts", text, nil)
		imports := ensureDrizzleImports(file.Source, []string{"eq"})
		if got := applied(text, imports.edits); got != want+"run();\n" {
			t.Errorf("%q: got %q", preamble, got)
		}
	}
}

func TestDrizzleImportKeepsTheCommentOfTheLastImport(t *testing.T) {
	text := "import a from 'a'; // eslint-disable-line\r\nrun();\r\n"
	file := sitefix.NewFile("a.ts", "/a.ts", text, nil)
	want := "import a from 'a'; // eslint-disable-line\r\nimport { eq } from 'drizzle-orm';\r\nrun();\r\n"
	if got := applied(text, ensureDrizzleImports(file.Source, []string{"eq"}).edits); got != want {
		t.Errorf("got %q", got)
	}
}
