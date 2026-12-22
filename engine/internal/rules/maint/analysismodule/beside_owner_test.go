package analysismodule

import (
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// besideProject is a project whose host has scan workers, and what its owner was told, in order.
type besideProject struct {
	scannedProject
	files projectFiles
	told  []string
	// brokenBeside makes every resolver of work beside the owner fail on the import it is asked for.
	brokenBeside bool
}

func newBesideProject() *besideProject {
	fileSystem := vfstest.FromMap(map[string]string{
		"/repo/src/main.ts":      "export const main = 1;",
		"/repo/types/first.d.ts": "import { main } from '../src/main';\nexport type First = typeof main;",
		"/repo/types/last.d.ts":  "export * from '../src/main';",
		"/repo/src/App.vue":      "<script setup lang=\"ts\">\nimport { main } from './main';\n</script>",
		"/repo/src/Panel.svelte": "<script>\nexport { main } from './main';\n</script>",
	}, true)
	project := &besideProject{files: projectFiles{
		inventory: []string{"src/App.vue", "src/Panel.svelte", "src/main.ts", "types/first.d.ts", "types/last.d.ts"},
		jsFiles:   []string{"src/main.ts"},
	}}
	createResolver := func(root string, files, declarations []string) model.ModuleResolver {
		return maintinputs.CreateResolver(fileSystem, root, files, declarations, nil)
	}
	project.scannedProject = scannedProject{fileSystem: fileSystem, root: "/repo", host: ScanHost{
		WorkerLimit: 2,
		NoteOnce:    func(key, _ string) { project.told = append(project.told, "note "+key) },
		CreateResolver: func(root string, files, declarations []string) model.ModuleResolver {
			project.told = append(project.told, "resolver of the owner")
			return createResolver(root, files, declarations)
		},
	}}
	project.host.Beside = func() BesideOwner {
		create := createResolver
		if project.brokenBeside {
			create = func(string, []string, []string) model.ModuleResolver {
				return model.ModuleResolver{Resolve: func(string, string, *ast.Node, func(model.UnscannedLocation)) (string, bool) {
					panic("no resolver beside the owner")
				}}
			}
		}
		return BesideOwner{FS: fileSystem, CreateResolver: create, Report: func() { project.told = append(project.told, "report") }}
	}
	return project
}

func (project *besideProject) defects() *fileDefects {
	return &fileDefects{host: project.host, skippedFiles: &[]model.SkippedFile{}}
}

func TestDeclarationsReadBesideTheOwnerAreTheOwnersReading(test *testing.T) {
	project := newBesideProject()
	wantIndex := jskit.NewMap[string, string]()
	want := declarationUsages(project.scannedProject, project.files, wantIndex, project.defects().record)
	if len(want) != 2 || len(want[0].Imports) != 1 || len(want[1].Reexports) != 1 || wantIndex.Len() != 2 {
		test.Fatalf("the owner's own reading is not the two declaration files: %+v", want)
	}
	project.told = nil
	read := startDeclarationUsages(project.scannedProject, project.files, true)
	index := jskit.NewMap[string, string]()
	index.Set("src/main.ts", "main")
	got := read(index, project.defects())
	if !reflect.DeepEqual(got, want) {
		test.Errorf("usages read beside the owner:\n%+v\nwant:\n%+v", got, want)
	}
	if keys := index.Keys(); !slices.Equal(keys, append([]string{"src/main.ts"}, wantIndex.Keys()...)) {
		test.Errorf("identifier index holds %v, want the declaration files after the scripts, in inventory order", keys)
	}
	if !slices.Equal(project.told, []string{"report"}) {
		test.Errorf("the owner was told %v, want only the report of the work beside it", project.told)
	}
}

// A fault is noted between the notes of the resolver, so the owner reads the files again in its usual order.
func TestAFaultyDeclarationIsReadAgainByTheOwner(test *testing.T) {
	project := newBesideProject()
	project.brokenBeside = true
	read := startDeclarationUsages(project.scannedProject, project.files, false)
	defects := project.defects()
	usages := read(nil, defects)
	if len(usages) != 2 || len(defects.stacks) != 0 {
		test.Errorf("the owner's reading gave %d usages and the faults %v, want both files without a fault", len(usages), defects.stacks)
	}
	if !slices.Equal(project.told, []string{"resolver of the owner"}) {
		test.Errorf("the owner was told %v, want its own reading without the report of the faulty one", project.told)
	}
}

func TestComponentsReadBesideTheOwnerAreTheOwnersReading(test *testing.T) {
	project := newBesideProject()
	want := readComponentImports(project.scannedProject, project.files)
	if !slices.Equal(want.files, []string{"src/App.vue", "src/Panel.svelte"}) || len(want.usages) != 2 {
		test.Fatalf("the owner's own reading is not the two components: %+v", want)
	}
	project.told = nil
	read := startComponentImports(project.scannedProject, project.files, model.ScanOptions{})
	if got := read(); !reflect.DeepEqual(got, want) {
		test.Errorf("imports read beside the owner:\n%+v\nwant:\n%+v", got, want)
	}
	if !slices.Equal(project.told, []string{"report"}) {
		test.Errorf("the owner was told %v, want only the report of the work beside it", project.told)
	}
}

func TestComponentsAreNotReadBesideAScanThatDoesNotAskForThem(test *testing.T) {
	project := newBesideProject()
	project.host.Beside = func() BesideOwner { panic("read the components beside the owner") }
	startComponentImports(project.scannedProject, project.files, model.ScanOptions{MayEnableRule: func(string) bool { return false }})
}

// Work that fails beside the owner fails on the owner, after what it had to say.
func TestWorkThatFailsBesideTheOwnerFailsOnTheOwner(test *testing.T) {
	project := newBesideProject()
	await := startBeside(project.scannedProject, func(scannedProject) int { panic("fault beside the owner") })
	defer func() {
		if failure := recover(); failure != "fault beside the owner" {
			test.Errorf("the owner failed with %v, want the fault of the work beside it", failure)
		}
		if !slices.Equal(project.told, []string{"report"}) {
			test.Errorf("the owner was told %v, want the report before the fault", project.told)
		}
	}()
	await()
}

// entryPointProject has an entry point by its manifest, a script run by hand and a file that is an entry point only
// where it holds nothing but a comment.
func entryPointProject(commentOnly string) *besideProject {
	sources := func(commentOnly string) vfs.FS {
		return vfstest.FromMap(map[string]string{
			"/repo/package.json":     `{"name":"project","main":"src/main.ts"}`,
			"/repo/src/main.ts":      "export const main = 1;",
			"/repo/src/other.ts":     "export const other = 1;",
			"/repo/src/kept.ts":      commentOnly,
			"/repo/scripts/build.ts": "console.log(1);",
		}, true)
	}
	project := newBesideProject()
	project.fileSystem = sources(commentOnly)
	project.files = projectFiles{
		inventory: []string{"package.json", "scripts/build.ts", "src/kept.ts", "src/main.ts", "src/other.ts"},
		jsFiles:   []string{"scripts/build.ts", "src/kept.ts", "src/main.ts", "src/other.ts"},
	}
	beside := sources("export const kept = 1;")
	project.host.Beside = func() BesideOwner {
		return BesideOwner{FS: beside, Report: func() { project.told = append(project.told, "report") }}
	}
	return project
}

// entryPointAnswers is what the entry points say of every script.
func entryPointAnswers(files projectFiles, entryPoints model.EntryPoints) map[string][3]bool {
	answers := map[string][3]bool{}
	for _, file := range files.jsFiles {
		answers[file] = [3]bool{entryPoints.IsEntryPoint(file), entryPoints.IsExecutableEntryPoint(file), entryPoints.IsToolingFile(file)}
	}
	return answers
}

func TestEntryPointsReadBesideTheOwnerAreTheOwnersReading(test *testing.T) {
	project := entryPointProject("// kept for the build")
	facts := jskit.NewMap[string, model.SourceFacts]()
	facts.Set("src/main.ts", model.SourceFacts{})
	owner := project.scannedProject
	owner.host.Beside = nil
	readByOwner, _ := startEntryPoints(owner, project.files, nil)
	want := entryPointAnswers(project.files, readByOwner(facts))
	entry, other := [3]bool{true, true, false}, [3]bool{}
	if !want["src/main.ts"][0] || want["src/kept.ts"] != entry || want["src/other.ts"] != other || !want["scripts/build.ts"][2] {
		test.Fatalf("the owner's own reading is not the manifest's entry, the kept file and the script: %v", want)
	}
	finish, _ := startEntryPoints(project.scannedProject, project.files, nil)
	entryPoints := finish(facts)
	if !slices.Equal(project.told, []string{"report"}) {
		test.Errorf("the owner was told %v, want only the report of the work beside it", project.told)
	}
	// The kept file holds a declaration in the file system of the work beside the owner, so this answer is read later
	// and through the owner's own.
	if got := entryPointAnswers(project.files, entryPoints); !reflect.DeepEqual(got, want) {
		test.Errorf("entry points read beside the owner answer %v, want %v", got, want)
	}
}

// The reading waits for the analysis. A scan that ends before it must not leave the goroutine waiting.
func TestTheReadingOfEntryPointsEndsWithAScanThatEndsEarly(test *testing.T) {
	project := entryPointProject("// kept for the build")
	before := runtime.NumGoroutine()
	_, abandon := startEntryPoints(project.scannedProject, project.files, nil)
	abandon()
	for deadline := time.Now().Add(10 * time.Second); runtime.NumGoroutine() > before; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			test.Fatal("the reading of entry points still waits for the analysis of a scan that has ended")
		}
	}
	if len(project.told) != 0 {
		test.Errorf("the owner of a scan that ended was told %v", project.told)
	}
}
