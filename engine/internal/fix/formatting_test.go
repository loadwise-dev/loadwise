package fix

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// rewriting is a formatter that replaces one text by another in the staged files, and counts its calls.
func rewriting(calls *int, before, after string) Formatter {
	return func(_ string, files []EditedFile) (Formatted, error) {
		*calls++
		formatted := Formatted{map[string]string{}, map[string]edit.ShownHunk{}}
		for _, file := range files {
			if text := strings.Replace(*file.After, before, after, 1); text != *file.After {
				formatted.Texts[file.File] = text
				original := edit.SplitRows(*file.Before)
				segments := edit.FollowSteps(edit.SegmentsOf(len(original), file.Hunks), *file.After, []string{text})
				maps.Copy(formatted.Hunks, edit.OwnedHunks(segments, original, edit.SplitRows(text)))
			}
		}
		return formatted, nil
	}
}

func TestFormattedTextIsWrittenOnlyWhenItIsSound(t *testing.T) {
	const declared = "declare function takes(value: number): void;\n// @ts-expect-error\n"
	for name, sample := range map[string]struct {
		source, before, after string
		format, formatted     string
		expected              string
	}{
		"in the project's style":  {"export const a = 'old';\n", "export const a = 'old';", "export const a='new';", "a='new'", "a = 'new'", "export const a = 'new';\n"},
		"a byte order mark stays": {"\ufeffexport const a = 'old';\n", "export const a = 'old';", "export const a='new';", "a='new'", "a = 'new'", "\ufeffexport const a = 'new';\n"},
		"a syntax error":          {"export const a = 'old';\n", "export const a = 'old';", "export const a='new';", "a='new'", "a = ", "export const a='new';\n"},
		// The directive covers only the row below it, so wrapping the argument moves the error out of its reach.
		"a type error": {declared + "takes('old');\nexport {};\n", "takes('old');", "takes('new');", "takes('new')", "takes(\n  'new',\n)", declared + "takes('new');\nexport {};\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, map[string]string{"a.ts": sample.source})
			line := 1 + strings.Count(sample.source[:strings.Index(sample.source, sample.before)], "\n")
			findings := []*jsv.Object{fixOf("1", replace("a.ts", line, sample.before, sample.after))}
			calls := 0
			options := Options{Directory: root, VerifyTypes: true, Format: rewriting(&calls, sample.format, sample.formatted)}
			if _, err := Preview(findings, options); err != nil || calls != 0 || textOf(t, root, "a.ts") != sample.source {
				t.Errorf("the preview: %v, %d calls of the formatter", err, calls)
			}
			written, err := Apply(findings, options)
			if err != nil || calls != 1 || len(written.Refused) != 0 {
				t.Fatalf("%v, %d calls of the formatter, refused %q", err, calls, refusals(written))
			}
			if text := textOf(t, root, "a.ts"); text != sample.expected {
				t.Errorf("a.ts %q", text)
			}
		})
	}
}

// A formatter can give a hunk more rows. An edit that waited for that hunk has to find its own row again.
func TestDeferredEditFollowsFormattedRows(t *testing.T) {
	const source = "declare function run(...values: number[]): void;\nrun(1);\nexport {};\n"
	root := project(t, map[string]string{"a.ts": source})
	calls := 0
	written, err := Apply([]*jsv.Object{
		fixOf("inner", replace("a.ts", 2, "run(1);", "run(9);")),
		fixOf("outer", replace("a.ts", 2, "run(1);", "try {\n  run(2, 3);\n  run(1);\n} catch {}")),
	}, Options{Directory: root, VerifyTypes: true, Format: rewriting(&calls, "run(2, 3);", "run(\n    2,\n    3,\n  );")})
	if err != nil || ids(written.Applied) != "outer,inner" || len(written.Refused) != 0 {
		t.Fatalf("%v, %+v", err, written)
	}
	expected := strings.Replace(source, "run(1);", "try {\n  run(\n    2,\n    3,\n  );\n  run(9);\n} catch {}", 1)
	if text := textOf(t, root, "a.ts"); text != expected {
		t.Errorf("a.ts %q", text)
	}
}

func TestStyleEditStaysOnItsRow(t *testing.T) {
	for _, separator := range []string{"\r", "\u2028", "\u2029"} {
		text := "one();\ntwo();\nthree();\n// comment" + separator + "untouched()\nchanged()\n"
		styled, err := inFileStyle(styledFile{"app.ts", text, []edit.StyleRegion{{Start: 4, End: 5, BeforeRows: []string{"original()"}}}})
		if err != nil || styled != text {
			t.Errorf("%q: %q, %v", separator, styled, err)
		}
	}
}

func trackedWrite(t *testing.T, root, name string) trackedFile {
	t.Helper()
	const text = "const value=2;\n"
	path := put(t, text, root, filepath.FromSlash(name))
	target, ok := authorizedTarget(path, root)
	if !ok {
		t.Fatalf("%s is not authorized", name)
	}
	return trackedFile{formattedFile{file: path, text: text}, target}
}

// The project's formatter can run code of the project, which may change the files while it formats.
func TestFormattedTextReplacesOnlyTheFileThatWasRead(t *testing.T) {
	const text, formatted = "const value=2;\n", "const value = 2;\n"
	for name, sample := range map[string]struct {
		formatted string
		meanwhile func(t *testing.T, root, outside string)
		written   bool
		expected  string
	}{
		"nothing happened":   {formatted, func(*testing.T, string, string) {}, true, formatted},
		"a new syntax error": {"const = 2;\n", func(*testing.T, string, string) {}, false, text},
		"an edit": {formatted, func(t *testing.T, root, _ string) {
			put(t, "const userEdit = true;\n", root, "src", "a.ts")
		}, false, "const userEdit = true;\n"},
		"a second name": {formatted, func(t *testing.T, root, outside string) {
			if err := os.Link(filepath.Join(root, "src", "a.ts"), filepath.Join(outside, "alias.ts")); err != nil {
				t.Skip(err)
			}
		}, false, text},
		"a folder that became a link": {formatted, func(t *testing.T, root, outside string) {
			put(t, text, outside, "a.ts")
			if err := os.Rename(filepath.Join(root, "src"), filepath.Join(root, "original")); err != nil {
				t.Fatal(err)
			}
			linkFolder(t, outside, filepath.Join(root, "src"))
		}, false, text},
	} {
		t.Run(name, func(t *testing.T) {
			root, outside := realFolder(t), realFolder(t)
			file := trackedWrite(t, root, "src/a.ts")
			sample.meanwhile(t, root, outside)
			written, err := file.publish(sample.formatted, root)
			if err != nil || written != sample.written {
				t.Errorf("written %v, %v", written, err)
			}
			if found := textOf(t, root, "src/a.ts"); found != sample.expected {
				t.Errorf("a.ts %q", found)
			}
		})
	}

	t.Run("an edit while the file is busy", func(t *testing.T) {
		root := realFolder(t)
		file := trackedWrite(t, root, "a.ts")
		busy := busyError()
		interceptRenames(t, func(to string) error {
			put(t, "const userEdit = true;\n", to)
			return busy
		})
		if written, err := file.publish(formatted, root); written || err != nil {
			t.Errorf("written %v, %v", written, err)
		}
		if found := textOf(t, root, "a.ts"); found != "const userEdit = true;\n" {
			t.Errorf("a.ts %q", found)
		}
	})

	t.Run("another run works on the file", func(t *testing.T) {
		root := realFolder(t)
		file := trackedWrite(t, root, "a.ts")
		err := fixwrite.WithTargetClaim(file.target, func() error {
			written, err := file.publish(formatted, root)
			var busy *fixwrite.ClaimBusyError
			if written || !errors.As(err, &busy) {
				t.Errorf("written %v, %v", written, err)
			}
			return nil
		})
		if err != nil || textOf(t, root, "a.ts") != text {
			t.Errorf("%v, a.ts %q", err, textOf(t, root, "a.ts"))
		}
	})
}

func TestAFileShortenedAfterItsFixIsLeftUnformatted(t *testing.T) {
	root := realFolder(t)
	file := put(t, "if (a) {\n\tb();\n}\n", root, "a.ts")
	tracker, change := newWriteTracker(root), replace("a.ts", 40, "c();", "if (c) {\n  d();\n}")
	tracker.record([]writtenChange{{change, change.Object()}})
	var notes []string
	tracker.format(root, "", func(note string) { notes = append(notes, note) })
	if len(notes) != 1 || !strings.Contains(notes[0], file) || textOf(t, root, "a.ts") != "if (a) {\n\tb();\n}\n" {
		t.Errorf("notes %q, a.ts %q", notes, textOf(t, root, "a.ts"))
	}
}

func TestLaterFixMovesPastTheRowsOfAnEarlierOne(t *testing.T) {
	root := realFolder(t)
	tracker, change := newWriteTracker(root), replace("a.ts", 2, "a", "comment\na")
	tracker.record([]writtenChange{{change, change.Object()}})
	moved := tracker.rebased([]edit.Change{replace("a.ts", 5, "b", "c"), replace("a.ts", 1, "b", "c"), replace("b.ts", 5, "b", "c")})
	if moved[0].Line != 6 || moved[1].Line != 1 || moved[2].Line != 5 {
		t.Errorf("moved to %d, %d and %d", moved[0].Line, moved[1].Line, moved[2].Line)
	}
}
