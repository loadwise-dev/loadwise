package analysismodule

import (
	"slices"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/authorship"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// BesideOwner is what work beside the scan's owner reads and resolves through. Notes and broken configs are the
// owner's to record, so they are held, in the order they were made, until the owner calls Report.
type BesideOwner struct {
	FS             vfs.FS
	CreateResolver func(root string, files []string, declarations []string) model.ModuleResolver
	Report         func()
}

// startBeside runs work that depends on the inventory alone beside the source analysis. The work gets a project that
// tells the owner nothing. The returned function waits for the result on the owner and gives the report that tells
// the owner what the work held back; work that failed has reported and fails again there.
func startBeside[Result any](project scannedProject, work func(beside scannedProject) Result) func() (Result, func()) {
	held := project.host.Beside()
	beside := project
	beside.fileSystem, beside.host.CreateResolver = held.FS, held.CreateResolver
	var result Result
	var failure any
	var wait sync.WaitGroup
	wait.Go(func() {
		defer func() { failure = recover() }()
		result = work(beside)
	})
	return func() (Result, func()) {
		wait.Wait()
		if failure != nil {
			held.Report()
			panic(failure)
		}
		return result, held.Report
	}
}

// copied is the lists as they are now, so nothing the scan does with its own lists can reach the work beside it.
func (files projectFiles) copied() projectFiles {
	return projectFiles{inventory: slices.Clone(files.inventory), jsFiles: slices.Clone(files.jsFiles), otherSources: slices.Clone(files.otherSources)}
}

// declarationReading is declarationUsages read beside the owner.
type declarationReading struct {
	usages      []model.ModuleUsage
	identifiers *jskit.Map[string, string]
	faulty      bool
}

// startDeclarationUsages reads the declaration files beside the source analysis and returns the function that gives
// the owner their usages. A host without scan workers reads them only when asked.
func startDeclarationUsages(project scannedProject, files projectFiles, indexIdentifiers bool) func(identifierIndex *jskit.Map[string, string], defects *fileDefects) []model.ModuleUsage {
	readOnOwner := func(identifierIndex *jskit.Map[string, string], defects *fileDefects) []model.ModuleUsage {
		return declarationUsages(project, files, identifierIndex, defects.record)
	}
	if project.host.Beside == nil {
		return readOnOwner
	}
	besideFiles := files.copied()
	await := startBeside(project, func(beside scannedProject) declarationReading {
		var reading declarationReading
		if indexIdentifiers {
			reading.identifiers = jskit.NewMap[string, string]()
		}
		reading.usages = declarationUsages(beside, besideFiles, reading.identifiers, func(string, *model.FailedSource) { reading.faulty = true })
		return reading
	})
	return func(identifierIndex *jskit.Map[string, string], defects *fileDefects) []model.ModuleUsage {
		reading, report := await()
		if reading.faulty {
			// Read again, so the note of a fault stands where it always did among the notes of the resolver.
			return readOnOwner(identifierIndex, defects)
		}
		report()
		if identifierIndex != nil {
			reading.identifiers.Each(identifierIndex.Set)
		}
		return reading.usages
	}
}

// startComponentImports reads the component files beside the source analysis, when the unused-module check will ask
// for them, and returns the function that gives the owner their imports. A host without scan workers reads them only
// when asked.
func startComponentImports(project scannedProject, files projectFiles, options model.ScanOptions) func() componentImports {
	if project.host.Beside == nil || !checksUnusedModules(options) {
		return func() componentImports { return readComponentImports(project, files) }
	}
	besideFiles := files.copied()
	await := startBeside(project, func(beside scannedProject) componentImports { return readComponentImports(beside, besideFiles) })
	return func() componentImports {
		imports, report := await()
		report()
		return imports
	}
}

// startSourceContext gives the findings their context from who wrote each file, beside the checks of the whole module
// graph. The returned function waits for that and does the same for the findings those checks added. The work beside
// the owner is alone in touching the findings and the judge until then. A host without scan workers does it all when
// asked.
func startSourceContext(project scannedProject, findings []*rule.Finding, known architecturequalitydata.ProjectSources, inventory []string) func(added []*rule.Finding) {
	contextualize := func(files vfs.FS, judge *authorship.Judge, findings []*rule.Finding) {
		known := known
		known.Files = files
		attachContextualReasons(findings, known)
		judge.Contextualize(findings, project.host.WorkerLimit)
	}
	if project.host.Beside == nil {
		return func(added []*rule.Finding) {
			judge := authorship.NewJudge(project.fileSystem, project.root, func() []string { return inventory })
			contextualize(project.fileSystem, judge, append(slices.Clone(findings), added...))
		}
	}
	await := startBeside(project, func(beside scannedProject) func(added []*rule.Finding) {
		judge := authorship.NewJudge(beside.fileSystem, project.root, func() []string { return inventory })
		contextualize(beside.fileSystem, judge, findings)
		return func(added []*rule.Finding) { contextualize(beside.fileSystem, judge, added) }
	})
	return func(added []*rule.Finding) {
		contextualizeAdded, report := await()
		contextualizeAdded(added)
		report()
	}
}

// scanEndedEarly ends the reading of entry points that waits for an analysis the scan never finished.
const scanEndedEarly = "the scan ended before its analysis"

// startEntryPoints reads the entry points beside the source analysis, up to where they ask what the analysis learned
// from each file. finish answers that on the owner and returns the entry points; abandon ends the reading of a scan
// that ends before it. A host without scan workers reads them when finish asks.
func startEntryPoints(project scannedProject, files projectFiles, testPaths *analysis.TestPaths) (finish func(fileFacts *jskit.Map[string, model.SourceFacts]) model.EntryPoints, abandon func()) {
	if project.host.Beside == nil {
		return func(fileFacts *jskit.Map[string, model.SourceFacts]) model.EntryPoints {
			return createEntryPoints(entryPointInput{
				fileSystem: project.fileSystem, root: project.root, inventory: files.inventory, sourceFiles: files.jsFiles,
				fileFacts: func() *jskit.Map[string, model.SourceFacts] { return fileFacts }, testPaths: testPaths, configs: project.configs,
			})
		}, func() {}
	}
	analysed := make(chan *jskit.Map[string, model.SourceFacts], 1)
	besideFiles := files.copied()
	await := startBeside(project, func(beside scannedProject) model.EntryPoints {
		return createEntryPoints(entryPointInput{
			fileSystem: beside.fileSystem, root: project.root, inventory: besideFiles.inventory, sourceFiles: besideFiles.jsFiles,
			fileFacts: func() *jskit.Map[string, model.SourceFacts] {
				fileFacts, finished := <-analysed
				if !finished {
					panic(scanEndedEarly)
				}
				return fileFacts
			},
			testPaths: testPaths, answersThrough: project.fileSystem,
			workers: project.host.WorkerLimit, newWorkerFS: project.host.NewWorkerFS, configs: project.configs,
		})
	})
	abandon = sync.OnceFunc(func() { close(analysed) })
	return func(fileFacts *jskit.Map[string, model.SourceFacts]) model.EntryPoints {
		analysed <- fileFacts
		abandon()
		entryPoints, report := await()
		report()
		return entryPoints
	}, abandon
}
