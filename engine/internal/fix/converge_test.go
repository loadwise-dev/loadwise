package fix

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// project is a folder with a strict tsconfig.json and the files.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := fixwrite.RealTarget(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files["tsconfig.json"] = `{"compilerOptions":{"strict":true,"noEmit":true,"types":[],"target":"es2022","module":"esnext","moduleResolution":"bundler"},"include":["**/*.ts"]}`
	for name, text := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func fixOf(id string, changes ...edit.Change) *jsv.Object {
	items := make([]any, len(changes))
	for index, change := range changes {
		items[index] = change.Object()
	}
	return jsv.NewObject(jsv.Member{Key: "id", Value: id}, jsv.Member{Key: "ruleId", Value: "rule"},
		jsv.Member{Key: "fix", Value: jsv.NewObject(jsv.Member{Key: "changes", Value: items})})
}

func replace(file string, line int, before, after string) edit.Change {
	return edit.Change{File: file, Line: line, Before: before, After: after}
}

func textOf(t *testing.T, root, name string) string {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}

func ids(findings []*jsv.Object) string {
	var names []string
	for _, finding := range findings {
		names = append(names, finding.Str("id"))
	}
	return strings.Join(names, ",")
}

func refusals(written *Written) string {
	var lines []string
	for _, refused := range written.Refused {
		lines = append(lines, refused.Finding.Str("id")+": "+refused.Reason)
	}
	return strings.Join(lines, "\n")
}

// applied runs Preview, which must write nothing, then Apply, and requires the same result of both.
func applied(t *testing.T, root string, findings []*jsv.Object) *Written {
	t.Helper()
	options := Options{Directory: root, VerifyTypes: true}
	before := map[string]string{}
	preview, err := Preview(findings, options)
	if err != nil {
		t.Fatal(err)
	}
	for _, update := range preview.Updates {
		if update.Before != nil {
			before[update.File] = *update.Before
			if contents, _ := os.ReadFile(update.File); string(contents) != *update.Before {
				t.Errorf("the preview changed %s", update.File)
			}
		} else if _, err := os.Stat(update.File); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the preview made %s", update.File)
		}
	}
	written, err := Apply(findings, options)
	if err != nil {
		t.Fatal(err)
	}
	if ids(written.Applied) != ids(preview.Applied) || refusals(written) != refusals(preview) {
		t.Errorf("preview %s %s, apply %s %s", ids(preview.Applied), refusals(preview), ids(written.Applied), refusals(written))
	}
	for _, update := range written.Updates {
		if contents, _ := os.ReadFile(update.File); string(contents) != *update.After {
			t.Errorf("%s holds %q", update.File, contents)
		}
	}
	return written
}

func TestApply(t *testing.T) {
	for _, sample := range []struct {
		name     string
		files    map[string]string
		findings []*jsv.Object
		expected map[string]string
		applied  string
		refused  string
	}{
		{
			name:     "several files, a mark and mixed line ends",
			files:    map[string]string{"a.ts": "\uFEFFconst a = 1;\r\nconst b = 2;\nexport { a, b };\r\n", "b.ts": "export const c = 1;\n"},
			findings: []*jsv.Object{fixOf("1", replace("a.ts", 1, "const a = 1;", "const a = 3;")), fixOf("2", replace("b.ts", 1, "export const c = 1;", "export const c = 2;"))},
			expected: map[string]string{"a.ts": "\uFEFFconst a = 3;\r\nconst b = 2;\nexport { a, b };\r\n", "b.ts": "export const c = 2;\n"},
			applied:  "1,2",
		},
		{
			name:     "a wrapper runs before the edit inside it",
			files:    map[string]string{"a.ts": "declare function run(value: number): void;\nrun(1);\nexport {};\n"},
			findings: []*jsv.Object{fixOf("inner", replace("a.ts", 2, "run(1);", "run(2);")), fixOf("outer", replace("a.ts", 2, "run(1);", "try {\n  run(1);\n} catch {}"))},
			expected: map[string]string{"a.ts": "declare function run(value: number): void;\ntry {\n  run(2);\n} catch {}\nexport {};\n"},
			applied:  "outer,inner",
		},
		{
			name:     "an overlap that cannot be followed waits for the next run",
			files:    map[string]string{"a.ts": "export const a = 1;\n"},
			findings: []*jsv.Object{fixOf("1", replace("a.ts", 1, "export const a = 1;", "export const a = 2;")), fixOf("2", replace("a.ts", 1, "export const a = 1;", "export const a = 3;"))},
			expected: map[string]string{"a.ts": "export const a = 2;\n"},
			applied:  "1", refused: "2: #1 changes a.ts:1 in this run; run the fix again after it",
		},
		{
			name:     "a syntax error is refused alone",
			files:    map[string]string{"a.ts": "export const a = 1;\nexport const b = 1;\n"},
			findings: []*jsv.Object{fixOf("bad", replace("a.ts", 1, "export const a = 1;", "export const a = ;")), fixOf("good", replace("a.ts", 2, "export const b = 1;", "export const b = 2;"))},
			expected: map[string]string{"a.ts": "export const a = 1;\nexport const b = 2;\n"},
			applied:  "good", refused: "the fix would introduce a syntax error",
		},
		{
			name:     "a type error is refused alone",
			files:    map[string]string{"a.ts": "export const a: number = 1;\nexport const b = 1;\nexport const c = 1;\n"},
			findings: []*jsv.Object{fixOf("bad", replace("a.ts", 1, "export const a: number = 1;", "export const a: number = 'x';")), fixOf("2", replace("a.ts", 2, "export const b = 1;", "export const b = 2;")), fixOf("3", replace("a.ts", 3, "export const c = 1;", "export const c = 2;"))},
			expected: map[string]string{"a.ts": "export const a: number = 1;\nexport const b = 2;\nexport const c = 2;\n"},
			applied:  "2,3", refused: "the fix would introduce a type error",
		},
		{
			name:     "imports of two fixes merge",
			files:    map[string]string{"a.ts": "export const a = 1;\n", "m.ts": "export const x = 1;\nexport const y = 1;\n"},
			findings: []*jsv.Object{fixOf("1", replace("a.ts", 1, "", "import { x } from './m';\n")), fixOf("2", replace("a.ts", 1, "", "import { y } from './m';\n"))},
			applied:  "1,2",
		},
		{
			name:  "one edit proposed twice, and a stale one beside a good one of another file",
			files: map[string]string{"a.ts": "export const a = 1;\n", "b.ts": "export const b = 1;\n"},
			findings: []*jsv.Object{fixOf("1", replace("a.ts", 1, "export const a = 1;", "export const a = 2;")), fixOf("2", replace("a.ts", 1, "export const a = 1;", "export const a = 2;")),
				fixOf("3", replace("b.ts", 1, "export const b = 1;", "export const b = 2;"))},
			expected: map[string]string{"a.ts": "export const a = 2;\n", "b.ts": "export const b = 2;\n"},
			applied:  "1,2,3",
		},
		{
			name:  "two fixes create the same helper",
			files: map[string]string{"a.ts": "export const a = 1;\nexport const b = 1;\n"},
			findings: []*jsv.Object{
				fixOf("1", replace("a.ts", 1, "export const a = 1;", "export const a = 2;"), edit.Change{File: "helper.ts", Line: 1, After: "export const helper = 1;\n", Create: true}),
				fixOf("2", replace("a.ts", 2, "export const b = 1;", "export const b = 2;"), edit.Change{File: "helper.ts", Line: 1, After: "export const helper = 1;\n", Create: true})},
			expected: map[string]string{"a.ts": "export const a = 2;\nexport const b = 2;\n", "helper.ts": "export const helper = 1;\n"},
			applied:  "1,2",
		},
		{
			name:  "a fix of two files is refused as a whole",
			files: map[string]string{"a.ts": "export const a = 1;\n", "b.ts": "export const b = 1;\nexport const c = 1;\n"},
			findings: []*jsv.Object{fixOf("both", replace("a.ts", 1, "export const a = 1;", "export const a = 2;"), replace("b.ts", 1, "export const b = 1;", "export const b = ;")),
				fixOf("right", replace("b.ts", 2, "export const c = 1;", "export const c = 2;"))},
			expected: map[string]string{"a.ts": "export const a = 1;\n", "b.ts": "export const b = 1;\nexport const c = 2;\n"},
			applied:  "right", refused: "both: ",
		},
		{
			name:  "a type error in another file refuses the fix that causes it",
			files: map[string]string{"reader.ts": "export const read = (): number => 1;\nexport const other = 1;\n", "route.ts": "import { read } from './reader';\nexport const result: number = read();\nexport const same = 1;\n"},
			findings: []*jsv.Object{fixOf("innocent", replace("route.ts", 3, "export const same = 1;", "export const same = 2;")), fixOf("cause", replace("reader.ts", 1, "export const read = (): number => 1;", "export const read = (): string => 'x';")),
				fixOf("beside", replace("reader.ts", 2, "export const other = 1;", "export const other = 2;"))},
			expected: map[string]string{"reader.ts": "export const read = (): number => 1;\nexport const other = 2;\n", "route.ts": "import { read } from './reader';\nexport const result: number = read();\nexport const same = 2;\n"},
			applied:  "innocent,beside", refused: "cause: ",
		},
		{
			name:     "an export that another file imports stays",
			files:    map[string]string{"reader.ts": "export const value = 1;\nexport const other = 2;\n", "route.ts": "import { value } from './reader';\nexport const result = value;\n"},
			findings: []*jsv.Object{fixOf("private", replace("reader.ts", 1, "export const value = 1;", "const value = 1;"))},
			expected: map[string]string{"reader.ts": "export const value = 1;\nexport const other = 2;\n"},
			refused:  "route.ts",
		},
		{
			name:     "two bindings of one name refuse every fix of the file",
			files:    map[string]string{"a.ts": "export function example() {\n  first();\n  second();\n}\ndeclare function first(): void;\ndeclare function second(): void;\n"},
			findings: []*jsv.Object{fixOf("1", replace("a.ts", 2, "  first();", "  const kept = first();")), fixOf("2", replace("a.ts", 3, "  second();", "  const kept = second();"))},
			expected: map[string]string{"a.ts": "export function example() {\n  first();\n  second();\n}\ndeclare function first(): void;\ndeclare function second(): void;\n"},
			refused:  "binding conflict",
		},
		{
			name:     "an earlier type error is not blamed on a fix",
			files:    map[string]string{"a.ts": "export const old: number = 'bad';\r\nexport const a = 1;\r\n"},
			findings: []*jsv.Object{fixOf("1", replace("a.ts", 2, "export const a = 1;", "export const a = 2;"))},
			expected: map[string]string{"a.ts": "export const old: number = 'bad';\r\nexport const a = 2;\r\n"},
			applied:  "1",
		},
		{
			name:     "a file that is not UTF-8 is left alone",
			files:    map[string]string{"a.ts": "export const a = 1;\n", "latin.ts": "export const b = '\xe9';\n"},
			findings: []*jsv.Object{fixOf("1", replace("a.ts", 1, "export const a = 1;", "export const a = 2;")), fixOf("2", replace("latin.ts", 1, "x", "y"))},
			expected: map[string]string{"a.ts": "export const a = 2;\n", "latin.ts": "export const b = '\xe9';\n"},
			applied:  "1", refused: "latin.ts",
		},
	} {
		t.Run(sample.name, func(t *testing.T) {
			root := project(t, sample.files)
			written := applied(t, root, sample.findings)
			if ids(written.Applied) != sample.applied {
				t.Errorf("applied %q", ids(written.Applied))
			}
			if found := refusals(written); !strings.Contains(found, sample.refused) || (found == "") != (sample.refused == "") {
				t.Errorf("refused %q", found)
			}
			for name, expected := range sample.expected {
				if text := textOf(t, root, name); text != expected {
					t.Errorf("%s: %q", name, text)
				}
			}
		})
	}
}

func TestRequireAllRefusesInvalidTextBeforeWritingSiblings(t *testing.T) {
	files := map[string]string{"a.ts": "one();\n", "latin.ts": "// \xe9\n"}
	root := project(t, files)
	findings := []*jsv.Object{
		fixOf("good", replace("a.ts", 1, "one();", "two();")),
		fixOf("bad", replace("latin.ts", 1, "x", "y")),
	}
	for _, dryRun := range []bool{true, false} {
		written, err := Apply(findings, Options{Directory: root, RequireAll: true, DryRun: dryRun})
		if written == nil || err == nil || !strings.Contains(err.Error(), "#bad:") || !strings.Contains(err.Error(), "latin.ts") {
			t.Fatalf("dry run %v: %v, %v", dryRun, written, err)
		}
		if len(written.Applied) != 0 || len(written.Updates) != 0 || len(written.Skipped) != 1 || len(written.Refused) != 2 {
			t.Errorf("dry run %v: %+v", dryRun, written)
		}
		for file, before := range files {
			if text := textOf(t, root, file); text != before {
				t.Errorf("%s changed to %q", file, text)
			}
		}
	}
}

func TestApplyWritesNothingWhenItStops(t *testing.T) {
	source := "export const a = 1;\n"
	good := func() *jsv.Object {
		return fixOf("good", replace("a.ts", 1, "export const a = 1;", "export const a = 2;"))
	}
	stop := errors.New("stopped")
	for name, sample := range map[string]struct {
		other    *jsv.Object
		options  Options
		expected string
	}{
		"outside":     {other: fixOf("out", replace("../b.ts", 1, "x", "y")), expected: "Fix #out targets a file outside the current project: ../b.ts"},
		"stale":       {other: fixOf("old", replace("b.ts", 1, "gone", "y")), expected: "changed since the scan. No fixes applied."},
		"require all": {other: fixOf("bad", replace("b.ts", 1, "export const b = 1;", "export const = ;")), options: Options{RequireAll: true}, expected: "Selected fixes could not all be applied. No files changed. #bad: "},
		"validation":  {options: Options{Validate: func([]fixwrite.Edit) error { return stop }}, expected: "stopped"},
		"edited meanwhile": {options: Options{Validate: func(updates []fixwrite.Edit) error {
			return os.WriteFile(updates[0].File, []byte("mine\n"), 0o644)
		}}, expected: "File changed while applying fixes"},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, map[string]string{"a.ts": source, "b.ts": "export const b = 1;\n"})
			findings := []*jsv.Object{good()}
			if sample.other != nil {
				findings = append(findings, sample.other)
			}
			sample.options.Directory = root
			written, err := Apply(findings, sample.options)
			if err == nil || !strings.Contains(err.Error(), sample.expected) {
				t.Errorf("%v %v", written, err)
			}
			if text := textOf(t, root, "a.ts"); text != source && text != "mine\n" {
				t.Errorf("a.ts: %q", text)
			}
			if entries, _ := os.ReadDir(root); len(entries) != 3 {
				t.Errorf("left behind: %v", entries)
			}
		})
	}
}
