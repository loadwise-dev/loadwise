package analysismodule

import (
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// checkUnusedModules is the unused-module check with the consumers and conventions the analysed scripts do not show.
func checkUnusedModules(project scannedProject, files projectFiles, options model.ScanOptions, input rootunused.UnusedModulesInput) []*rule.Finding {
	if len(enabledRules(options, "unreferenced-file", "unused-export")) == 0 {
		return rootunused.CheckUnusedModules(input)
	}
	componentFiles := filterFiles(files.inventory, sharedmisc.IsImporterFile)
	addComponentImports(project, files.jsFiles, componentFiles, &input)
	addPlatformImports(project, files, componentFiles, &input)
	findings := rootunused.CheckUnusedModules(input)
	markComponentKitExports(project, files.inventory, findings)
	return findings
}

// componentSource is one parsed component; source is nil when its imports cannot be known.
type componentSource struct {
	source *ast.SourceFile
}

// addComponentImports makes what .vue, .svelte and .astro files import count as used. They are not reported on.
func addComponentImports(project scannedProject, jsFiles []string, componentFiles []string, input *rootunused.UnusedModulesInput) {
	if len(componentFiles) == 0 {
		return
	}
	components := parseComponents(project, componentFiles)
	resolve := project.host.CreateResolver(project.root, jsFiles, componentFiles)
	for index, file := range componentFiles {
		var usage model.ModuleUsage
		parsed := components[index].source
		if parsed == nil || contain(func() { usage = collectModuleUsage(parsed, file, resolve) }) != nil {
			// Its imports are unknown, so unused findings say so instead of reading as certain.
			input.UnreadableImporter = file
			continue
		}
		// Nothing is reported on a component, so what it re-exports counts as used.
		for _, reexport := range usage.Reexports {
			usage.Imports = append(usage.Imports, model.ModuleImport{To: reexport.To, Names: model.ImportedNames{All: true}})
		}
		input.ImporterFiles = append(input.ImporterFiles, file)
		input.ImporterUsages = append(input.ImporterUsages, usage)
	}
}

// parseComponents reads and parses in parallel; only resolving the imports needs the one shared resolver.
func parseComponents(project scannedProject, files []string) []componentSource {
	parsed := make([]componentSource, len(files))
	workers := 1
	if project.host.NewWorkerFS != nil {
		workers = max(1, min(project.host.WorkerLimit, len(files)))
	}
	var next atomic.Int64
	var wait sync.WaitGroup
	for range workers {
		fileSystem := project.fileSystem
		if workers > 1 {
			fileSystem = project.host.NewWorkerFS()
		}
		wait.Go(func() {
			for index := int(next.Add(1)) - 1; index < len(files); index = int(next.Add(1)) - 1 {
				// A panic leaves source nil, the same as an unreadable component.
				contain(func() { parsed[index].source = parseComponent(fileSystem, platformJoin(project.root, files[index])) })
			}
		})
	}
	wait.Wait()
	return parsed
}

// parseComponent is the syntax tree of a component's scripts, or nil when they cannot be read.
func parseComponent(fileSystem vfs.FS, absolute string) *ast.SourceFile {
	text, err := system.ReadComponentSource(fileSystem, absolute, "Component")
	if err != nil {
		return nil
	}
	script, err := sharedmisc.ExtractImporterScript(absolute, text)
	if err != nil {
		return nil
	}
	scriptKind := core.ScriptKindTS
	if script.TSX {
		scriptKind = core.ScriptKindTSX
	}
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: absolute, Path: tspath.Path(absolute)}, script.Text, scriptKind)
}
