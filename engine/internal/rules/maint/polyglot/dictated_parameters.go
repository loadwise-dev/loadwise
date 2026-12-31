package polyglot

import (
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
)

const (
	registeredHandlerReason = "Nothing in its package calls this function by name: it is only registered or passed on as a value. Whoever holds it decides the parameters and their order."
	exposedCommandReason    = "An attribute exposes this function to a framework that generates the call, and nothing else in this file calls it."
	importedInterfaceReason = "The comment on this method says it implements an interface of an imported package, which fixes the parameters and their order."
	overriddenMethodReason  = "This method overrides one of its base class, which fixes the parameters and their order."
)

var (
	goFunctionName   = regexp.MustCompile(`\bfunc\s*(\([^)]*\)\s*)?(\w+)\s*$`)
	assignedVariable = regexp.MustCompile(`^\s*(?:var\s+)?\w+\s*:?=\s*(?:\w+\.)?$`)
	// The keyword among the modifiers of the declaration that ends the text, after its attributes. A comment never matches:
	// its line starts with a slash or a star, or a closing star and slash follow it.
	csharpOverride   = regexp.MustCompile(`(?m)^\s*(?:\[[^\]]*\]\s*)*(?:[a-z]+\s+)*override\s[^/;{}]*\z`)
	rustAttribute    = regexp.MustCompile(`^#\[\s*(?:\w+::)*(\w+)`)
	rustFunctionName = regexp.MustCompile(`(?s)^.*\bfn\s+(\w+)`)
	// Attributes that register the function with a framework: Tauri commands, Dart bindings, web routes, GraphQL fields,
	// UI components and AI tools.
	// wasm_bindgen, napi and pyfunction are not among them, because JavaScript and Python callers pass the arguments by
	// position.
	registeringRustAttributes = map[string]bool{"command": true, "frb": true, "get": true, "post": true, "put": true,
		"patch": true, "delete": true, "head": true, "options": true, "route": true, "handler": true,
		"graphql": true, "component": true, "tool": true}
)

// dictatedParameters is the reason a signature is not its author's to regroup, or "". `before` is the source up to
// the parameter list, `after` the rest of it.
func (s *scan) dictatedParameters(file, extension, before, after string) string {
	switch extension {
	case ".go":
		if s.implementsImportedInterface(file, before) {
			return importedInterfaceReason
		}
		if s.onlyPassedAsValue(file, before) {
			return registeredHandlerReason
		}
		if isEmptyGoFunction(after) {
			return emptyGoFunctionReason
		}
	case ".java":
		if injectedByFramework(before, after) {
			return injectedMethodReason
		}
	case ".py":
		if isFrappeCallback(before, after) {
			return frappeCallbackReason
		}
	case ".cs":
		if csharpOverride.MatchString(linesOfDeclaration(before)) {
			return overriddenMethodReason
		}
	case ".rs":
		if exposedByRustAttribute(before) && !calledInRustFile(before, after) {
			return exposedCommandReason
		}
	}
	return ""
}

var (
	goMethodName = regexp.MustCompile(`\bfunc\s*\([^)]*\)\s*(\w+)\s*$`)
	// The comment line starts with the statement, with at most the method's own name before it.
	implementedInterface = regexp.MustCompile(`^//\s*(?:(\w+)\s+)?[Ii]mplements\s+(?:the\s+)?\[?\*?(\w+)\.[A-Z]\w*\]?`)
	majorVersion         = regexp.MustCompile(`^v\d+$`)
	goModulePath         = regexp.MustCompile(`(?m)^module\s+"?([^\s"]+)`)
)

// implementsImportedInterface reads the comment right above a method, such as `// X implements the [op.Y] interface`.
func (s *scan) implementsImportedInterface(file, before string) bool {
	method := goMethodName.FindStringSubmatch(lastLine(before))
	if method == nil {
		return false
	}
	for end := strings.LastIndexByte(before, '\n'); end >= 0; end = strings.LastIndexByte(before[:end], '\n') {
		line := strings.TrimSpace(lastLine(before[:end]))
		if !strings.HasPrefix(line, "//") {
			return false
		}
		if found := implementedInterface.FindStringSubmatch(line); found != nil && (found[1] == "" || found[1] == method[1]) {
			return s.isOutsideModule(file, importedGoPath(before, found[2]))
		}
	}
	return false
}

// isOutsideModule is whether the package is not one of the project's own, whose interfaces it can change.
func (s *scan) isOutsideModule(file, importPath string) bool {
	if importPath == "" || strings.Contains("/"+importPath+"/", "/internal/") {
		return false
	}
	for folder := path.Dir(file); ; folder = path.Dir(folder) {
		content, err := observed.ReadFile(filepath.Join(s.request.Root, filepath.FromSlash(folder), "go.mod"))
		if module := goModulePath.FindSubmatch(content); err == nil && module != nil {
			return importPath != string(module[1]) && !strings.HasPrefix(importPath, string(module[1])+"/")
		}
		if folder == "." || folder == "/" {
			return false
		}
	}
}

// importedGoPath is the path of the package that the file imports under the name, as an alias or as its last part.
func importedGoPath(source, name string) string {
	parsed, err := parser.ParseFile(token.NewFileSet(), "", source, parser.ImportsOnly)
	if parsed == nil || err != nil {
		return ""
	}
	for _, imported := range parsed.Imports {
		importPath := strings.Trim(imported.Path.Value, `"`)
		local := path.Base(importPath)
		if majorVersion.MatchString(local) {
			local = path.Base(path.Dir(importPath))
		}
		if imported.Name != nil {
			local = imported.Name.Name
		}
		if local == name {
			return importPath
		}
	}
	return ""
}

// onlyPassedAsValue looks for the function's name through its package folder: a router table, a map or a callback
// argument names it without calling it. Other packages can call an exported function, so only unexported ones qualify.
func (s *scan) onlyPassedAsValue(file, before string) bool {
	declaration := goFunctionName.FindStringSubmatch(lastLine(before))
	if declaration == nil {
		return false
	}
	isMethod, name := declaration[1] != "", declaration[2]
	if ast.IsExported(name) {
		return false
	}
	passed := false
	sources := s.goPackageSources(path.Dir(file))
	for _, source := range sources {
		if !strings.Contains(source.text, name) {
			continue
		}
		for _, start := range goIdentifierOffsets(source.text, name) {
			use := goReferenceAt(source.text, start, start+len(name), isMethod)
			if use == goCall {
				return false
			}
			passed = passed || use == goValue
		}
	}
	return passed && !calledByOwnFunction(sources, name, isMethod) && !calledWhereStored(sources, name, isMethod)
}

// goIdentifierOffsets is where the code of a Go file has the name. Comments and strings are not code.
func goIdentifierOffsets(source, name string) []int {
	files := token.NewFileSet()
	file := files.AddFile("", files.Base(), len(source))
	var words scanner.Scanner
	words.Init(file, []byte(source), nil, 0)
	var offsets []int
	for {
		position, kind, text := words.Scan()
		if kind == token.EOF {
			return offsets
		}
		if kind == token.IDENT && text == name {
			offsets = append(offsets, file.Offset(position))
		}
	}
}

// calledByOwnFunction finds `retry(putBranch)` where the package's own `retry` calls the function it is given: the
// package then decides the parameters after all.
func calledByOwnFunction(sources []goSource, name string, isMethod bool) bool {
	for _, source := range sources {
		if !strings.Contains(source.text, name) {
			continue
		}
		for _, call := range goNodes[*ast.CallExpr](source) {
			position := slices.IndexFunc(call.Args, func(argument ast.Expr) bool {
				return goNameOf(argument) == name && isGoSelector(argument) == isMethod
			})
			if position >= 0 && callsItsParameter(sources, call.Fun, position) {
				return true
			}
		}
	}
	return false
}

// callsItsParameter is whether a function of the package calls the parameter at a position.
func callsItsParameter(sources []goSource, called ast.Expr, position int) bool {
	function := goNameOf(called)
	if function == "" {
		return false
	}
	for _, source := range sources {
		if !strings.Contains(source.text, function) {
			continue
		}
		for _, declaration := range goNodes[*ast.FuncDecl](source) {
			isMethod := declaration.Recv != nil
			if declaration.Name.Name == function && isMethod == isGoSelector(called) && declaration.Body != nil && callsName(declaration.Body, parameterNameAt(declaration, position)) {
				return true
			}
		}
	}
	return false
}

func callsName(body ast.Node, name string) bool {
	found := false
	ast.Inspect(body, func(node ast.Node) bool {
		call, isCall := node.(*ast.CallExpr)
		found = found || isCall && name != "" && !isGoSelector(call.Fun) && goNameOf(call.Fun) == name
		return !found
	})
	return found
}

func parameterNameAt(declaration *ast.FuncDecl, position int) string {
	for _, field := range declaration.Type.Params.List {
		for _, name := range field.Names {
			if position == 0 {
				return name.Name
			}
			position--
		}
	}
	return ""
}

// goNodes are the nodes of one kind in a Go file, none when the file does not parse.
func goNodes[Kind ast.Node](source goSource) []Kind {
	parsed := source.parse()
	if parsed == nil {
		return nil
	}
	var nodes []Kind
	ast.Inspect(parsed, func(node ast.Node) bool {
		if wanted, matches := node.(Kind); matches {
			nodes = append(nodes, wanted)
		}
		return true
	})
	return nodes
}

// parsedGo is nil when the file does not parse.
func parsedGo(source string) *ast.File {
	parsed, err := parser.ParseFile(token.NewFileSet(), "", source, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	return parsed
}

// goNameOf is `run` for both `run` and `s.run`.
func goNameOf(expression ast.Expr) string {
	switch named := expression.(type) {
	case *ast.Ident:
		return named.Name
	case *ast.SelectorExpr:
		return named.Sel.Name
	}
	return ""
}

func isGoSelector(expression ast.Expr) bool {
	_, isSelector := expression.(*ast.SelectorExpr)
	return isSelector
}

type goReference int

const (
	goUnrelated goReference = iota
	goCall
	goValue
)

func goReferenceAt(source string, start, end int, isMethod bool) goReference {
	line := source[strings.LastIndexByte(source[:start], '\n')+1 : start]
	if strings.HasPrefix(line, "func ") && goFunctionName.MatchString(line+source[start:end]) {
		return goUnrelated
	}
	if strings.HasSuffix(line, ".") != isMethod {
		return goUnrelated
	}
	rest := strings.TrimLeft(source[end:], " \t")
	switch {
	case rest == "" || strings.HasPrefix(rest, ":"):
		return goUnrelated
	case rest[0] == '(' || rest[0] == '[':
		return goCall
	case assignedVariable.MatchString(line):
		// The project calls the variable itself, so the signature is its own.
		return goCall
	case strings.IndexByte(",)}\r\n;", rest[0]) >= 0:
		return goValue
	}
	return goUnrelated
}

type goSource struct {
	text  string
	parse func() *ast.File
}

func newGoSource(text string) goSource {
	return goSource{text: text, parse: sync.OnceValue(func() *ast.File { return parsedGo(text) })}
}

// goPackageSources are the package's own files, without tests: a test may call a handler that nothing else calls.
func (s *scan) goPackageSources(folder string) []goSource {
	if known, found := s.goPackages[folder]; found {
		return known
	}
	var sources []goSource
	for _, file := range s.request.Files {
		if path.Dir(file) != folder || !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			continue
		}
		if content, err := observed.ReadFile(filepath.Join(s.request.Root, filepath.FromSlash(file))); err == nil {
			sources = append(sources, newGoSource(string(content)))
		}
	}
	if s.goPackages == nil {
		s.goPackages = map[string][]goSource{}
	}
	s.goPackages[folder] = sources
	return sources
}

// exposedByRustAttribute reads the attribute lines right above the function.
func exposedByRustAttribute(before string) bool {
	for end := strings.LastIndexByte(before, '\n'); end >= 0; end = strings.LastIndexByte(before[:end], '\n') {
		line := strings.TrimSpace(lastLine(before[:end]))
		if strings.HasPrefix(line, "//") {
			continue
		}
		attribute := rustAttribute.FindStringSubmatch(line)
		if attribute == nil {
			return false
		}
		if registeringRustAttributes[attribute[1]] {
			return true
		}
	}
	return false
}

// calledInRustFile finds `open(…)`, `self.open(…)` and `Self::open(…)`. The function of another module or value that has
// the same name, as in `File::open(…)`, is not this one.
func calledInRustFile(before, after string) bool {
	declaration := rustFunctionName.FindStringSubmatch(before)
	if declaration == nil {
		return false
	}
	// The group finds a declaration `fn get(` or an attribute `#[get(`, which are no calls.
	call := maintanalysis.IdentifierPattern(`(?:^|[^\w.:]|\bself\.|\b[sS]elf::)(\bfn\s+|#\[\s*)?` + regexp.QuoteMeta(declaration[1]) + `\s*(?:::<[^()]*>\s*)?\(`)
	source := before + after
	for _, found := range call.FindAllStringSubmatchIndex(source, -1) {
		line := strings.TrimSpace(lastLine(source[:found[1]]))
		if found[2] < 0 && !strings.HasPrefix(line, "//") {
			return true
		}
	}
	return false
}

// linesOfDeclaration starts at the line where the statement or member before the declaration ends.
func linesOfDeclaration(before string) string {
	previousEnd := strings.LastIndexAny(before, "{};") + 1
	return before[strings.LastIndexByte(before[:previousEnd], '\n')+1:]
}

func lastLine(text string) string {
	return text[strings.LastIndexByte(text, '\n')+1:]
}
