package engine

import (
	"path"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// notesAndSkips are the notes and the skipped files of a maintainability scan, in the order the scan made them.
func notesAndSkips(t *testing.T, project map[string]string, workers int) ([]rule.Note, []model.SkippedFile) {
	t.Helper()
	files := map[string]any{}
	for name, text := range project {
		files[path.Join("/repo/project", name)] = text
	}
	fileSystem := &kindFS{scanFS: newScanFS(vfstest.FromMap(files, true))}
	program := &rule.Program{Scan: &rule.Scan{FS: fileSystem, CurrentDirectory: "/repo/project"}, FS: fileSystem}
	fileSystem.program = program
	result, err := scanMaint(program, protocol.MaintRequest{Root: "/repo/project", WorkerLimit: workers})
	if err != nil {
		t.Fatal(err)
	}
	return program.TakeKeyedNotes(), result.SkippedFiles
}

// The declaration files and the components are read beside the source analysis when a scan has workers. Their
// resolvers read configs no script is under, and what they say about them stays where a scan without workers says it.
func TestWorkBesideTheOwnerTellsItsNotesWhereTheOwnerDid(t *testing.T) {
	component := "<script setup lang=\"ts\">\nimport { main } from '../src/main';\n</script>"
	project := map[string]string{
		"package.json":          `{"private":true}`,
		"tsconfig.json":         `{}`,
		"src/tsconfig.json":     `{"compilerOptions":{"optionOfTheScripts":true}}`,
		"src/main.ts":           "export const main = 1;",
		"types/tsconfig.json":   `{"compilerOptions":{"optionOfTheDeclarations":true}}`,
		"types/globals.d.ts":    "import '../src/main';",
		"typings/tsconfig.json": `{"compilerOptions":`,
		"typings/more.d.ts":     "import '../src/main';",
		"panels/tsconfig.json":  `{"compilerOptions":{"optionOfThePanels":true}}`,
		"panels/Panel.vue":      component,
		"widgets/tsconfig.json": `{"compilerOptions":`,
		"widgets/Widget.vue":    component,
	}
	notes, skipped := notesAndSkips(t, project, 1)
	var told []string
	for _, note := range notes {
		for _, folder := range []string{"src", "types", "typings", "panels", "widgets"} {
			if strings.Contains(note.Line, folder+"/tsconfig.json") || strings.Contains(note.Line, folder+`\tsconfig.json`) {
				told = append(told, folder)
			}
		}
	}
	if want := []string{"src", "types", "typings", "panels", "widgets"}; !reflect.DeepEqual(told, want) {
		t.Fatalf("a scan without workers noted the configs of %v, want %v: %v", told, want, notes)
	}
	besideNotes, besideSkipped := notesAndSkips(t, project, 4)
	if !reflect.DeepEqual(besideNotes, notes) {
		t.Errorf("notes with workers:\n%v\nwithout:\n%v", besideNotes, notes)
	}
	if !reflect.DeepEqual(besideSkipped, skipped) {
		t.Errorf("skipped files with workers:\n%v\nwithout:\n%v", besideSkipped, skipped)
	}
}

// What a resolver beside the owner held reaches the owner as the same calls in the same order.
func TestHeldReportsReplayInTheOrderTheyWereMade(t *testing.T) {
	type report struct {
		noteKey, noteLine string
		config            tsconfig.BrokenConfig
	}
	reports := []report{
		{noteKey: "ignored:a", noteLine: "Note: a"},
		{config: tsconfig.BrokenConfig{File: "/repo/one/tsconfig.json", Message: "first"}},
		{noteLine: "Note: plain"},
		{noteKey: "ignored:owner", noteLine: "Note: the owner said this already"},
		{config: tsconfig.BrokenConfig{File: "/repo/owner/tsconfig.json", Message: "the owner read this already"}},
		{config: tsconfig.BrokenConfig{File: "/repo/two/tsconfig.json", Message: "second"}},
		{noteKey: "ignored:a", noteLine: "Note: a, again"},
		{noteKey: "ignored:b", noteLine: "Note: b"},
	}
	newOwner := func() (*rule.Program, *brokenConfigs) {
		program := &rule.Program{}
		broken := &brokenConfigs{program: program, root: "/repo"}
		program.NoteOnce("ignored:owner", "Note: owner")
		broken.record(tsconfig.BrokenConfig{File: "/repo/owner/tsconfig.json", Message: "owner"})
		return program, broken
	}
	tell := func(program *rule.Program, record func(tsconfig.BrokenConfig)) {
		for _, reported := range reports {
			switch {
			case reported.noteKey != "":
				program.NoteOnce(reported.noteKey, reported.noteLine)
			case reported.noteLine != "":
				program.Note(reported.noteLine)
			default:
				record(reported.config)
			}
		}
	}
	owner, broken := newOwner()
	tell(owner, broken.record)

	besideOwner, besideBroken := newOwner()
	held := &heldReports{program: &rule.Program{}}
	tell(held.program, held.record)
	if besideOwner.NoteCount() != 2 || len(besideBroken.skipped) != 1 {
		t.Fatalf("the owner heard of held reports before the replay: %d notes, %v", besideOwner.NoteCount(), besideBroken.skipped)
	}
	held.replay(besideOwner, besideBroken)

	if want, got := owner.TakeKeyedNotes(), besideOwner.TakeKeyedNotes(); len(want) != 7 || !reflect.DeepEqual(got, want) {
		t.Errorf("replayed notes:\n%v\nwant the 7 of the owner's own goroutine:\n%v", got, want)
	}
	if !reflect.DeepEqual(besideBroken.skipped, broken.skipped) || len(broken.skipped) != 3 {
		t.Errorf("replayed broken configs %v, want %v", besideBroken.skipped, broken.skipped)
	}
}
