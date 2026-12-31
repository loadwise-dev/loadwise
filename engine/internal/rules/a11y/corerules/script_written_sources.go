package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// The scripts whose writes can name an element of a page: the ones it links, the one a build inlines into it, and the
// source of the bundle it loads.

// A bundle is read no further than this many modules.
const maxBundleModules = 600

// writerSource is one script of the page, parsed only when an element asks about it.
type writerSource struct {
	path, text string
	script     *pageScript
	// built is true for a script that a build step puts on the page, which no other reader of page scripts sees.
	built bool
}

func (source *writerSource) read(fileSystem vfs.FS) *scriptReading {
	if source.script == nil {
		source.script = readPageScript(fileSystem, source.path)
		if source.script == nil {
			source.script = &pageScript{}
		}
	}
	if source.script.root == nil {
		return nil
	}
	return source.script.read()
}

type writerSourcesKey struct{}

func writerSources(context *RuleContext) []*writerSource {
	return context.Document.Memo(writerSourcesKey{}, func() any {
		var sources []*writerSource
		for _, script := range context.Document.Memo(pageScriptsKey{}, func() any { return readPageScripts(context) }).([]*pageScript) {
			sources = append(sources, &writerSource{path: script.path, text: script.source, script: script})
		}
		return append(sources, builtSources(context)...)
	}).([]*writerSource)
}

// A build step puts its output where a comment such as `/* REVIEW_JS */` stands. A remark in words is no placeholder.
var inlinedScriptPlaceholder = regexp.MustCompile(`^/\*\s*\w*(?:_(?:JS|SCRIPTS?)|(?:JS|SCRIPTS?)_)\w*\s*\*/$`)

func builtSources(context *RuleContext) []*writerSource {
	var paths []string
	for _, element := range template.WalkElements(context.Document.Roots) {
		if element.TagName != "script" {
			continue
		}
		if address, linked := template.StaticAttributeText(element, "src"); linked {
			paths = append(paths, bundleModules(context, element, address)...)
		} else if path := inlinedSibling(context, element); path != "" {
			paths = append(paths, path)
		}
	}
	var sources []*writerSource
	for _, path := range paths {
		if text, err := system.ReadBoundedSource(context.FileSystem, path, "Page script"); err == nil {
			sources = append(sources, &writerSource{path: path, text: text, built: true})
		}
	}
	return sources
}

// inlinedSibling is the script of the page's own name, for a page that holds only a placeholder for it.
func inlinedSibling(context *RuleContext, element *template.MarkupElement) string {
	if !inlinedScriptPlaceholder.MatchString(strings.TrimSpace(inlineScriptText(context.Document, element))) {
		return ""
	}
	page := tspath.NormalizePath(context.Document.File)
	stem := strings.TrimSuffix(page, tspath.GetAnyExtensionFromPath(page, nil, false))
	return firstModule(context.FileSystem, []string{stem + ".js", stem + ".ts"})
}

func inlineScriptText(document *template.MarkupDocument, element *template.MarkupElement) string {
	_, content, _ := strings.Cut(template.TextFrom(document, element.Line, element.Column), ">")
	content, _, _ = strings.Cut(content, "</script")
	return content
}

// bundleModules are the entry that the project's build names for a script the checkout does not hold, and the modules
// that the entry imports by a relative path.
func bundleModules(context *RuleContext, element *template.MarkupElement, address string) []string {
	address, _, _ = strings.Cut(address, "?")
	if address == "" || strings.Contains(address, "//") || linkedScript(context.FileSystem, context.Document.File, element) != "" {
		return nil
	}
	root := nearestPackage(context.FileSystem, context.Document.File)
	if root == "" {
		return nil
	}
	entry := bundleEntry(context.FileSystem, root, address)
	if entry == "" {
		return nil
	}
	modules := []string{entry}
	seen := map[string]bool{entry: true}
	for index := 0; index < len(modules); index++ {
		for _, found := range importedModules(context.FileSystem, modules[index]) {
			if !seen[found] && len(modules) < maxBundleModules {
				seen[found] = true
				modules = append(modules, found)
			}
		}
	}
	return modules
}

// importedModules are the scripts that a module imports by a relative path.
func importedModules(fileSystem vfs.FS, module string) []string {
	text, err := system.ReadBoundedSource(fileSystem, module, "Page script")
	if err != nil {
		return nil
	}
	var modules []string
	for _, imported := range relativeImport.FindAllStringSubmatch(importsOf(text), -1) {
		if found := resolveModule(fileSystem, module, "", imported[1]); found != "" && !strings.HasSuffix(found, ".json") {
			modules = append(modules, found)
		}
	}
	return modules
}

// The longest import statement worth reading.
const maxImportLength = 4000

// importsOf cuts a module off after its last import, since searching the code below costs time in a large bundle.
func importsOf(text string) string {
	return text[:min(len(text), strings.LastIndex(text, "import")+maxImportLength)]
}

var configuredEntry = regexp.MustCompile(`\b(?:entryPoints|entry|input)\s*:\s*\[?\s*['"]([^'"\n]+)['"]`)
var commandEntry = regexp.MustCompile(`\besbuild\s+([\w./-]+\.[jt]sx?)\b[^"\n]*--outfile=`)
var buildScriptName = regexp.MustCompile(`^(?:package\.json|(?:[\w-]+\.)?config\.[cm]?[jt]s|[\w.-]*(?:build|bundle|esbuild)[\w.-]*\.[cm]?[jt]s)$`)

var buildLineComment = regexp.MustCompile(`(?m)^\s*//.*$`)

// bundleEntry is the one source file that the build files naming this output give as its entry.
func bundleEntry(fileSystem vfs.FS, root, address string) string {
	var entries []string
	output := regexp.MustCompile(`(?:^|[^\w.-])((?:[\w.$-]*/)*)` + regexp.QuoteMeta(tspath.GetBaseFileName(address)) + `(?:[^\w.-]|$)`)
	folder := lastFolder(tspath.GetDirectoryPath(address))
	for _, directory := range []string{root, tspath.CombinePaths(root, "scripts")} {
		for _, name := range fileSystem.GetAccessibleEntries(directory).Files {
			if !buildScriptName.MatchString(name) {
				continue
			}
			text, err := system.ReadBoundedSource(fileSystem, tspath.CombinePaths(directory, name), "Build script")
			text = buildLineComment.ReplaceAllString(text, "")
			if err != nil || !writesTo(output.FindAllStringSubmatch(text, -1), folder) {
				continue
			}
			entries = append(entries, namedEntries(fileSystem, root, text)...)
		}
	}
	slices.Sort(entries)
	if entries = slices.Compact(entries); len(entries) != 1 {
		return ""
	}
	return entries[0]
}

// namedEntries are the source files that a build script names as entries.
func namedEntries(fileSystem vfs.FS, root, script string) []string {
	var entries []string
	for _, found := range slices.Concat(configuredEntry.FindAllStringSubmatch(script, -1), commandEntry.FindAllStringSubmatch(script, -1)) {
		if path := firstModule(fileSystem, []string{tspath.CombinePaths(root, found[1])}); path != "" {
			entries = append(entries, path)
		}
	}
	return entries
}

// writesTo is false when each output of that name goes to a folder other than the one the page loads from.
func writesTo(outputs [][]string, folder string) bool {
	return slices.ContainsFunc(outputs, func(output []string) bool {
		written := lastFolder(output[1])
		return written == "" || folder == "" || written == folder
	})
}

// lastFolder is "dist" for "./dist/", "" for a path that names no folder.
func lastFolder(path string) string {
	name := tspath.GetBaseFileName(strings.TrimRight(path, "/"))
	if strings.Trim(name, ".") == "" {
		return ""
	}
	return name
}

type idLookupsKey struct{}

// idLookups are the functions of the page's scripts that find an element by the id they are given.
func idLookups(context *RuleContext) map[string]bool {
	return context.Document.Memo(idLookupsKey{}, func() any {
		names := map[string]bool{}
		for _, source := range writerSources(context) {
			if !strings.Contains(source.text, "getElementById") {
				continue
			}
			if reading := source.read(context.FileSystem); reading != nil {
				addIDLookups(source.script.root, names)
			}
		}
		return names
	}).(map[string]bool)
}

func addIDLookups(root *ast.Node, names map[string]bool) {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if _, argument := documentLookup(node); argument != nil && scriptCalledName(node.AsCallExpression()) == "getElementById" {
			function := ast.FindAncestor(node, ast.IsFunctionLike)
			if function != nil && len(function.Parameters()) == 1 && isUseOf(argument, function.Parameters()[0]) && returnsLookup(function, node) {
				if name := functionName(function); name != "" {
					names[name] = true
				}
			}
		}
		return node.ForEachChild(visit)
	}
	visit(root)
}

// returnsLookup is true when whatever the function returns is the element that the lookup finds, and not a relative of it.
func returnsLookup(function, lookup *ast.Node) bool {
	body := function.Body()
	if body == nil || !ast.IsBlock(body) {
		return body != nil && holdsLookup(body, lookup, 0)
	}
	returned, same := false, true
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if node.Kind == ast.KindReturnStatement && node.Expression() != nil {
			returned = true
			same = same && holdsLookup(node.Expression(), lookup, 0)
		}
		return node.ForEachChild(visit)
	}
	visit(body)
	return returned && same
}

// holdsLookup reads the lookup, a name or cache entry that holds it, and the absence of an element.
func holdsLookup(expression, lookup *ast.Node, steps int) bool {
	expression = ast.SkipOuterExpressions(expression, ast.OEKAll)
	switch {
	case steps > maxTargetSteps:
		return false
	case expression == lookup, expression.Kind == ast.KindNullKeyword, ast.IsElementAccessExpression(expression):
		return true
	case ast.IsCallExpression(expression):
		// `cache.get(id)`
		return scriptCalledName(expression.AsCallExpression()) == "get"
	case ast.IsBinaryExpression(expression):
		binary := expression.AsBinaryExpression()
		return holdsLookup(binary.Left, lookup, steps+1) && holdsLookup(binary.Right, lookup, steps+1)
	case !ast.IsIdentifier(expression):
		return false
	}
	declaration := declarationOf(expression)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return expression.Text() == "undefined"
	}
	initial := declaration.AsVariableDeclaration().Initializer
	return initial == nil || holdsLookup(initial, lookup, steps+1)
}

// functionName is the name of a function declaration or of the variable that holds a function, "" otherwise.
func functionName(function *ast.Node) string {
	var name *ast.Node
	switch {
	case ast.IsFunctionDeclaration(function):
		name = function.Name()
	case ast.IsVariableDeclaration(function.Parent):
		name = function.Parent.Name()
	}
	if name == nil || !ast.IsIdentifier(name) {
		return ""
	}
	return name.Text()
}
