package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	interopReason        = "Node reads this export when a CommonJS module requires the file, so no import names it."
	localHelperReason    = "Another exported function calls this helper locally. Keep the helper and review only its entry in module.exports."
	testDataReason       = "This file is data for tests, often copied from elsewhere, so it is not trimmed to what they use."
	keptExportReason     = "A comment above this export says that it is meant to stay without an import here."
	unnamedDefaultReason = "This default export has no name and other exports of the file are in use, so a tool or a host may load it by the path of the file. Check that before removing it."
	folderCommandReason  = "A package script gives the folder of this file to a tool, which can load the default export of each file in it."
	documentExportReason = "This GraphQL document is read by the code generator of the project, so it is used without an import."
	typeAssertionReason  = "This type only makes the compiler check its argument, so nothing is meant to import it. Exporting it keeps it from being reported as unused inside the file."
	moduleExportsName    = "module.exports"
	linesAboveExport     = 3
	defaultExportName    = "default"
)

var testDataFolder = regexp.MustCompile(`(?:^|/)testdata/`)

// keptExport is how the tools that look for unused exports are told to skip one, and the TSDoc tag for a public name.
var keptExport = regexp.MustCompile(`ts-unused-exports:disable|ts-prune-ignore|knip-ignore|import/no-unused-modules|@public\b`)

// explainHostExports gives context to unused exports that something other than an import uses.
func explainHostExports(project scannedProject, inventory []string, findings []*rule.Finding) {
	byFile := map[string][]*rule.Finding{}
	var files []string
	for _, finding := range findings {
		if finding.RuleID() != "unused-export" || finding.String("contextualReason") != "" {
			continue
		}
		if byFile[finding.File()] == nil {
			files = append(files, finding.File())
		}
		byFile[finding.File()] = append(byFile[finding.File()], finding)
	}
	if len(files) == 0 {
		return
	}
	documents := readGeneratorDocuments(project, inventory)
	givenToTools := foldersGivenToTools(project, inventory)
	parallel.For(len(files), project.host.WorkerLimit, func(index int) {
		file := files[index]
		module := exportingModule{project: project, file: file, generates: documents.cover(file), inToolFolder: slices.ContainsFunc(givenToTools, func(folder string) bool {
			return nodepath.Posix.Dirname(file) == folder
		})}
		module.lines = strings.Split(readSmallFile(project.fileSystem, project.root, file), "\n")
		if module.contains("exports") {
			module.localHelpers = rootunused.LocalCommonJSHelpers(module.statements())
		}
		for _, finding := range byFile[file] {
			if reason := module.reasonFor(finding); reason != "" {
				hideUnused(finding, reason)
			}
		}
	})
}

type exportingModule struct {
	project                 scannedProject
	file                    string
	lines                   []string
	generates, inToolFolder bool
	source                  *ast.SourceFile
	localHelpers            map[string]bool
}

func (module *exportingModule) reasonFor(finding *rule.Finding) string {
	name := finding.String("exportName")
	switch {
	case name == moduleExportsName:
		return interopReason
	case testDataFolder.MatchString(module.file):
		return testDataReason
	case module.keepsLine(finding.Line()):
		return keptExportReason
	case module.localHelpers[name]:
		return localHelperReason
	case name == defaultExportName && module.inToolFolder:
		return folderCommandReason
	case name == defaultExportName && module.defaultsToUnnamedFunction():
		return unnamedDefaultReason
	case name != defaultExportName && module.generates && module.isDocument(name):
		return documentExportReason
	case name != defaultExportName && module.assertsType(name):
		return typeAssertionReason
	case name != defaultExportName && module.assertsConstantType(name):
		return constantAssertionReason
	}
	return ""
}

func (module *exportingModule) keepsLine(line int) bool {
	if line > len(module.lines) {
		return false
	}
	for above := line - 2; above >= max(0, line-1-linesAboveExport); above-- {
		text := strings.TrimSpace(module.lines[above])
		if !strings.HasPrefix(text, "//") && !strings.HasPrefix(text, "*") && !strings.HasPrefix(text, "/*") {
			return false
		}
		if keptExport.MatchString(text) {
			return true
		}
	}
	return false
}

// contains is a cheap test before the file is parsed.
func (module *exportingModule) contains(text string) bool {
	return slices.ContainsFunc(module.lines, func(line string) bool { return strings.Contains(line, text) })
}

func (module *exportingModule) statements() []*ast.Node {
	if module.source == nil {
		module.source = parseScript(module.project.fileSystem, platformJoin(module.project.root, module.file))
	}
	if module.source == nil {
		return nil
	}
	return module.source.Statements.Nodes
}

var unnamedDefault = regexp.MustCompile(`^\s*export\s+default\s+(?:async\s+)?(?:function\s*\*?\s*\(|\(|\w+\s*=>)`)

func (module *exportingModule) defaultsToUnnamedFunction() bool {
	return slices.ContainsFunc(module.lines, unnamedDefault.MatchString) && slices.ContainsFunc(module.statements(), func(statement *ast.Node) bool {
		if ast.IsExportAssignment(statement) {
			return ast.IsFunctionLike(statement.Expression())
		}
		return ast.IsFunctionDeclaration(statement) && tsx.HasModifier(statement, ast.KindDefaultKeyword) && statement.Name() == nil
	})
}

func (module *exportingModule) isDocument(name string) bool {
	return slices.ContainsFunc([]string{"gql`", "graphql`", "gql(", "graphql("}, module.contains) && slices.ContainsFunc(module.statements(), func(statement *ast.Node) bool {
		return slices.Contains(declaredNames(statement), name) && ast.IsVariableStatement(statement) && holdsDocument(statement)
	})
}

// folderOption is an option of React Email, or one that names what the files in the folder are. With `--dir` most tools,
// such as Vitest and Next, are told where to look for their own files, which says nothing about default exports.
var folderOption = regexp.MustCompile(`(?:\bemail\s+(?:dev|export)\b[^&|;]*?\s--dir|\s--(?:pages-dir|stories-dir))(?:\s+|=)["']?([\w./@-]+)`)

// foldersGivenToTools are the folders in options such as `email dev --dir ../../emails/templates`.
func foldersGivenToTools(project scannedProject, inventory []string) []string {
	var folders []string
	for folder, command := range packageCommands(project, inventory) {
		for _, match := range folderOption.FindAllStringSubmatch(command, -1) {
			folders = append(folders, strings.TrimSuffix(nodepath.Posix.Join(folder, match[1]), "/"))
		}
	}
	return folders
}

// assertsType finds `export type Checked = Assert<Exclude<Keys, keyof typeof handlers>>`, where the file declares
// `type Assert<T extends never> = T`: compiling it is the whole use.
func (module *exportingModule) assertsType(name string) bool {
	if !module.contains("extends never") {
		return false
	}
	assertions := map[string]bool{}
	for _, statement := range module.statements() {
		if ast.IsTypeAliasDeclaration(statement) && isAssertionAlias(statement) {
			assertions[statement.Name().Text()] = true
		}
	}
	return slices.ContainsFunc(module.statements(), func(statement *ast.Node) bool {
		if !ast.IsTypeAliasDeclaration(statement) || statement.Name().Text() != name {
			return false
		}
		checked := statement.Type()
		return ast.IsTypeReferenceNode(checked) && ast.IsIdentifier(checked.AsTypeReferenceNode().TypeName) &&
			assertions[checked.AsTypeReferenceNode().TypeName.Text()]
	})
}

// isAssertionAlias is `type Assert<T extends never> = T`, or one with `true` or `never` as its body.
func isAssertionAlias(statement *ast.Node) bool {
	parameters := statement.TypeParameters()
	if len(parameters) != 1 {
		return false
	}
	parameter := parameters[0].AsTypeParameterDeclaration()
	if parameter.DefaultType != nil || parameter.Constraint == nil || parameter.Constraint.Kind != ast.KindNeverKeyword {
		return false
	}
	body := statement.Type()
	if ast.IsTypeReferenceNode(body) {
		name := body.AsTypeReferenceNode().TypeName
		return ast.IsIdentifier(name) && name.Text() == parameters[0].Name().Text()
	}
	return body.Kind == ast.KindNeverKeyword || ast.IsLiteralTypeNode(body) && body.AsLiteralTypeNode().Literal.Kind == ast.KindTrueKeyword
}
