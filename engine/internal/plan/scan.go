package plan

import (
	"path/filepath"
	"slices"
	"time"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// scan is scan of scanSources: the program jobs of one config's roots, or of the standalone sweep when config is "".
func (run *sourceRun) scan(configRoots []string, options *tsconfig.Object, analyzes func(string) bool, config string) {
	started := time.Now()
	if config == "" {
		configRoots = run.supportedScripts(configRoots)
	}
	componentSkips := len(run.skipped.Entries)
	selection := run.components.Select(configRoots, analyzes, isSourceInput)
	// recordSkippedFile prints each new skip as it records it.
	for _, skipped := range run.skipped.Entries[componentSkips:] {
		run.note(system.TerminalSafe("Note: " + skipped.Reason + " Skipped the script blocks of that component."))
	}
	if len(selection.Inputs) == 0 {
		run.timings.Batching += time.Since(started)
		return
	}
	roots := nativeScripts(selection.Roots)
	inputs := nativeScripts(selection.Inputs)
	settings := tsconfig.WithoutEmitOptions(options)
	settings.Set("noEmit", true)
	settings.Set("ignoreDeprecations", "6.0")
	settingsJSON := tsconfig.Stringify(settings)
	var packages [][2]string
	if config != "" {
		packages = run.workspaceFor(filepath.Dir(config))
	} else {
		packages = run.commonWorkspace()
	}
	batches := [][]string{inputs}
	var allInputs, retainedFacts *jskit.Set[string]
	if config != "" {
		limit := run.batchSourceBytes()
		if run.exceedsBatchLimit(roots, limit) {
			allInputs = jskit.NewSet(inputs...)
			batches, retainedFacts = run.batchedInputs(roots, inputs, allInputs, config, limit)
		}
	}
	if len(batches) > 1 {
		run.sharedLibs = true
	}
	for _, batch := range batches {
		programRoots := roots
		if len(batches) > 1 {
			batchSet := jskit.NewSet[string]()
			for _, file := range batch {
				batchSet.Add(file)
			}
			programRoots = perfcore.BatchRoots(roots, allInputs, batchSet, retainedFacts)
		}
		programInputs := batch
		if config != "" {
			owned := time.Now()
			programInputs = slices.DeleteFunc(slices.Clone(batch), func(file string) bool { return !run.analyzesRoot(config, file) })
			run.timings.RootOwners += time.Since(owned)
			started = started.Add(time.Since(owned))
		}
		recordsFiles, enables := run.planSchemaTooling(run.usesReferences || len(batches) > 1)
		job := &programJob{
			index:                     run.plannedPrograms,
			config:                    config,
			roots:                     programRoots,
			inputs:                    programInputs,
			settings:                  settingsJSON,
			workspacePackages:         packages,
			virtualScripts:            run.virtualScriptsOf(programRoots),
			sharesLibs:                run.sharedLibs,
			recordsSchemaToolingFiles: recordsFiles,
			enablesSchemaTooling:      enables,
			recordsEmails:             run.scansWholeProject() && run.analyzesSchemaTooling,
			merges:                    run.usesReferences || run.mergesFindings() || len(batches) > 1,
			skipOffset:                len(run.skipped.Entries),
		}
		run.plannedPrograms++
		for _, root := range programRoots {
			job.sourceBytes += run.rootBytes(root)
		}
		run.pending = append(run.pending, job)
		if run.concurrency.off {
			run.timings.Batching += time.Since(started)
			run.runPending()
		}
	}
	run.timings.Batching += time.Since(started)
}

// nativeScripts spells the virtual script paths the component port writes with `/` as path.resolve does.
func nativeScripts(files []string) []string {
	native := make([]string, len(files))
	for index, file := range files {
		if _, isScript := sharedmisc.ComponentOfScript(file); isScript {
			file = resolveNative(file)
		}
		native[index] = file
	}
	return native
}

// planSchemaTooling is plan of schemaToolingTracker.
func (run *sourceRun) planSchemaTooling(usesReferences bool) (recordsFiles, enables bool) {
	if !run.tracksSchemaTooling {
		return false, false
	}
	recordsFiles = !usesReferences || run.schemaToolingEnabled
	if !usesReferences {
		run.schemaToolingEnabled = true
	}
	return recordsFiles, !usesReferences
}

// rootBytes is the UTF-16 length of a virtual script, else the root's size on disk.
func (run *sourceRun) rootBytes(root string) int {
	if text, ok := run.components.Read(root); ok {
		return utf16Length(text)
	}
	return run.sizeOf(root)
}

func utf16Length(text string) int {
	length := 0
	for _, char := range text {
		length += utf16.RuneLen(char)
	}
	return length
}

func (run *sourceRun) virtualScriptsOf(roots []string) [][2]string {
	scripts := [][2]string{}
	for _, root := range roots {
		if text, ok := run.components.Read(root); ok {
			scripts = append(scripts, [2]string{canonicalFileName(resolveNative(root)), text})
		}
	}
	return scripts
}

// Inputs are a subset of the normalized roots, so the sum over all roots
// bounds the distinct inputs plus non-inputs. Use the planner's disk sizes
// here. Virtual script text is charged separately when sizing the worker job.
func (run *sourceRun) exceedsBatchLimit(roots []string, remaining int) bool {
	prefetch(roots, func(file string) { run.sizeOf(file) })
	for _, file := range roots {
		size := run.sizeOf(file)
		if size < 0 || size > remaining {
			return true
		}
		remaining -= size
	}
	return false
}

// batchedInputs splits a config too large for one program.
func (run *sourceRun) batchedInputs(roots, inputs []string, allInputs *jskit.Set[string], config string, limit int) ([][]string, *jskit.Set[string]) {
	read := time.Now()
	isFactFile := run.factFileMatcher(inputs)
	elapsed := time.Since(read)
	run.timings.FactFiles += elapsed
	// scan adds its whole time to Batching.
	run.timings.Batching -= elapsed
	planned := perfcore.PlanConfigBatches(nil, perfcore.ConfigBatchPlanInput{
		Roots:      roots,
		Inputs:     inputs,
		AllInputs:  allInputs,
		ConfigName: relativePosix(run.cwd, config),
		PackageOf:  run.packageOf,
		ReadFile:   run.readFile,
		IsFactFile: isFactFile,
		SizeOf:     run.sizeOf,
		Limit:      limit,
	})
	if len(planned.Batches) > 1 {
		run.batchedConfigs = append(run.batchedConfigs, BatchedConfig{Config: relativePosix(run.cwd, config), Batches: len(planned.Batches)})
	}
	for _, note := range planned.Notes {
		run.note(note)
	}
	return planned.Batches, planned.RetainedFacts
}

// mergesFindings is mergesFindings of scanSources: several configs can include the same file, which must report once.
func (run *sourceRun) mergesFindings() bool {
	return run.sharesFilesAcrossConfigs || slices.ContainsFunc(run.source.Entries, func(entry workspace.ScanEntry) bool {
		return entry.Companion
	})
}

// batchSourceBytes is batchSourceBytes of program-batches.ts.
func (run *sourceRun) batchSourceBytes() int {
	configured, valid := jskit.ToNumber(run.getenv(batchSourceBytesVariable))
	if run.getenv(batchSourceBytesVariable) != "" && valid && configured > 0 && configured < float64(1<<53) {
		return max(1, int(configured))
	}
	return defaultBatchSourceBytes
}

// workspaceFor is the package map around a config's folder.
func (run *sourceRun) workspaceFor(directory string) [][2]string {
	key := fileKey(directory)
	if packages, ok := run.packages[key]; ok {
		return packages
	}
	if run.packagesAround == nil {
		run.packagesAround = workspace.PackagesAroundScan(run.tree.Directories(), resolvePath(run.cwd, run.source.Directory), func(line string) {
			// Discovery may have named the same manifest.
			if !slices.Contains(*run.notes, line) {
				run.note(line)
			}
		})
	}
	packages, err := run.packagesAround(directory)
	if err != nil {
		throw(err.Error())
	}
	run.packages[key] = packages
	return packages
}

// commonWorkspace is the package map every entry shares, or none. Node compares the maps by identity, one per
// workspace root; equal contents stand for that.
func (run *sourceRun) commonWorkspace() [][2]string {
	entries := run.source.Entries
	if len(entries) == 0 {
		return nil
	}
	first := run.workspaceFor(filepath.Dir(entries[0].Config))
	for _, entry := range entries[1:] {
		if !slices.Equal(run.workspaceFor(filepath.Dir(entry.Config)), first) {
			return nil
		}
	}
	return first
}

// runPending is runPending of scanSources: the pending jobs go to the engine in one request. Without Options.Engine
// only the first is planned, so the replay stops there.
func (run *sourceRun) runPending() {
	if len(run.pending) == 0 {
		return
	}
	jobs := run.pending
	run.pending = nil
	if run.options.Engine != nil {
		run.executePending(jobs)
		return
	}
	run.programRequest(jobs)
	panic(stopScan{})
}
