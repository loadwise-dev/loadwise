package analysismodule

import (
	"strings"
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
func checkUnusedModules(project scannedProject, files projectFiles, options model.ScanOptions, components func() componentImports, input rootunused.UnusedModulesInput) []*rule.Finding {
	if !checksUnusedModules(options) {
		return rootunused.CheckUnusedModules(input)
	}
	componentFiles := filterFiles(files.inventory, sharedmisc.IsImporterFile)
	components().addTo(&input)
	readNamedComponents(project, files, markdownComponents(project, files, input)).addTo(&input)
	addPlatformImports(project, files, componentFiles, &input)
	input.SiblingUsages = append(input.SiblingUsages, chromeImports(project, files, input)...)
	input.SiblingUsages = append(input.SiblingUsages, webpackImports(project, files, input)...)
	findings := rootunused.CheckUnusedModules(input)
	markComponentKitExports(project, files.inventory, findings)
	explainUnresolvedImports(input, findings)
	return findings
}

// checksUnusedModules is whether a rule that asks for the consumers outside the analysed scripts may report.
func checksUnusedModules(options model.ScanOptions) bool {
	return len(enabledRules(options, "unreferenced-file", "unused-export")) > 0
}

// An empty component has no imports. A nil source otherwise means a failed read or parse.
type componentSource struct {
	source *ast.SourceFile
	empty  bool
}

// componentImports holds references from component files, including MDX pages.
type componentImports struct {
	unreadable string
	files      []string
	usages     []model.ModuleUsage
}

// addTo makes what the components import count as used. They are not reported on.
func (imports componentImports) addTo(input *rootunused.UnusedModulesInput) {
	if imports.unreadable != "" {
		// Unused findings say so instead of reading as certain.
		input.UnreadableImporter = imports.unreadable
	}
	input.ImporterFiles = append(input.ImporterFiles, imports.files...)
	input.ImporterUsages = append(input.ImporterUsages, imports.usages...)
}

// readComponentImports parses the components and resolves what they import.
func readComponentImports(project scannedProject, files projectFiles) componentImports {
	nearby := nearbyMDX(files.jsFiles)
	componentFiles := filterFiles(files.inventory, func(file string) bool {
		return sharedmisc.IsImporterFile(file) || nearby(file)
	})
	return readNamedComponents(project, files, componentFiles)
}

func readNamedComponents(project scannedProject, files projectFiles, componentFiles []string) componentImports {
	var imports componentImports
	if len(componentFiles) == 0 {
		return imports
	}
	components := parseComponents(project, componentFiles)
	var resolve model.ModuleResolver
	for index, file := range componentFiles {
		if components[index].empty {
			continue
		}
		if resolve.Resolve == nil {
			resolve = project.host.CreateResolver(project.root, files.jsFiles, componentFiles)
		}
		var usage model.ModuleUsage
		parsed := components[index].source
		if parsed == nil || contain(func() { usage = collectModuleUsage(parsed, file, resolve) }) != nil {
			imports.unreadable = file
			continue
		}
		// Nothing is reported on a component, so what it re-exports counts as used.
		for _, reexport := range usage.Reexports {
			usage.Imports = append(usage.Imports, model.ModuleImport{To: reexport.To, Names: model.ImportedNames{All: true}})
		}
		imports.files = append(imports.files, file)
		imports.usages = append(imports.usages, usage)
	}
	return imports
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
				contain(func() { parsed[index] = readComponent(fileSystem, platformJoin(project.root, files[index])) })
			}
		})
	}
	wait.Wait()
	return parsed
}

func readComponent(fileSystem vfs.FS, absolute string) componentSource {
	if !strings.HasSuffix(absolute, ".mdx") {
		return componentSource{source: parseComponent(fileSystem, absolute)}
	}
	text, err := system.ReadComponentSource(fileSystem, absolute, "MDX")
	if err != nil {
		return componentSource{}
	}
	script := mdxScript(text)
	if script == "" {
		return componentSource{empty: true}
	}
	source := createSourceFile(absolute, script)
	if len(source.Diagnostics()) != 0 {
		return componentSource{empty: true}
	}
	return componentSource{source: source}
}

// parseComponent is the syntax tree of a component's scripts, or nil when they cannot be read.
func parseComponent(fileSystem vfs.FS, absolute string) *ast.SourceFile {
	text, err := system.ReadComponentSource(fileSystem, absolute, "Component")
	if err != nil {
		return nil
	}
	return parseComponentText(absolute, text)
}

func parseComponentText(absolute string, text string) *ast.SourceFile {
	if strings.HasSuffix(absolute, ".md") {
		// Ignore Markdown examples in fences. Only a leading component script supplies imports.
		leading := strings.TrimSpace(text)
		if !strings.HasPrefix(leading, "<script") {
			return createSourceFile(absolute, "")
		}
		if end := strings.Index(leading, "</script>"); end >= 0 {
			text = leading[:end+len("</script>")]
		}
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
