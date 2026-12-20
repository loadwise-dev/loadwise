package maint

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// deprecated-apis.ts: `new Buffer(literal)` becomes the explicit factory, and `url.parse(literal).field` becomes
// `new URL(literal).field` where the WHATWG parser reads the same value.

var urlModules = []string{"url", "node:url"}

// positionOfLineAndCharacter is sourceFile.getPositionOfLineAndCharacter, both zero-based with the character in
// UTF-16 units; false where TypeScript's debug assertions throw.
func positionOfLineAndCharacter(source *ast.SourceFile, line int, character int) (int, bool) {
	starts := source.ECMALineMap()
	if line < 0 || line >= len(starts) || character < 0 {
		return 0, false
	}
	text := source.Text()
	lineStart := int(starts[line])
	lineEnd := len(text)
	if line+1 < len(starts) {
		lineEnd = int(starts[line+1])
	}
	width := tsx.UTF16Len(text[lineStart:lineEnd])
	if (line+1 < len(starts) && character >= width) || character > width {
		return 0, false
	}
	return lineStart + tsx.ByteOffset(text[lineStart:lineEnd], character), true
}

// flaggedCall is the call the finding starts at: its offset is the start of the `new`, the callee or the receiver.
func flaggedCall(input sitefix.Input, isCandidate func(candidate *ast.Node) bool) *ast.Node {
	line, lineOK := input.Finding.Number("line")
	column, columnOK := input.Finding.Number("column")
	if !lineOK || !columnOK || line != float64(int(line)) || column != float64(int(column)) {
		return nil
	}
	offset, ok := positionOfLineAndCharacter(input.File.Source, int(line)-1, int(column)-1)
	if !ok {
		return nil
	}
	return tsx.FindAncestor(input.Node, func(candidate *ast.Node) bool {
		return isCandidate(candidate) && start(candidate) == offset
	})
}

func declaredIdentifier(node *ast.Node) *ast.Node {
	switch node.Kind {
	case ast.KindImportSpecifier, ast.KindImportClause, ast.KindNamespaceImport, ast.KindImportEqualsDeclaration,
		ast.KindVariableDeclaration, ast.KindParameter, ast.KindBindingElement, ast.KindFunctionDeclaration,
		ast.KindFunctionExpression, ast.KindClassDeclaration, ast.KindClassExpression:
		if name := node.Name(); name != nil && ast.IsIdentifier(name) {
			return name
		}
	}
	return nil
}

// declaresName: whether the file declares `name` itself, so a use of it is not the global. Importing `Buffer` from
// the Node module that defines it still names the same class.
func declaresName(source *ast.SourceFile, name string, definingModules []string) bool {
	declared := false
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if declared {
			return
		}
		identifier := declaredIdentifier(node)
		if identifier == nil || identifier.Text() != name {
			return
		}
		declaration := tsx.FindAncestor(node, ast.IsImportDeclaration)
		fromDefiningModule := declaration != nil && ast.IsStringLiteral(declaration.AsImportDeclaration().ModuleSpecifier) &&
			slices.Contains(definingModules, declaration.AsImportDeclaration().ModuleSpecifier.Text())
		if !fromDefiningModule {
			declared = true
		}
	})
	return declared
}

func isBufferConstruction(node *ast.Node) bool {
	return (ast.IsNewExpression(node) || ast.IsCallExpression(node)) && ast.IsIdentifier(node.Expression()) &&
		node.Expression().Text() == "Buffer"
}

// bufferReplacement: `new Buffer(5)` allocates, `new Buffer('text')` copies; which one a variable means is unknowable.
func bufferReplacement(arguments []*ast.Node) string {
	if len(arguments) == 0 || len(arguments) > 2 {
		return ""
	}
	first := arguments[0]
	if first.Kind == ast.KindNumericLiteral {
		if len(arguments) == 1 {
			return "Buffer.alloc"
		}
		return ""
	}
	copiesText := first.Kind == ast.KindStringLiteral || first.Kind == ast.KindNoSubstitutionTemplateLiteral
	if copiesText || (first.Kind == ast.KindArrayLiteralExpression && len(arguments) == 1) {
		return "Buffer.from"
	}
	return ""
}

func replaceBufferConstruction(input sitefix.Input) *sitefix.Result {
	if declaresName(input.File.Source, "Buffer", []string{"buffer", "node:buffer"}) {
		return nil
	}
	call := flaggedCall(input, isBufferConstruction)
	if call == nil {
		return nil
	}
	replacement := bufferReplacement(tsx.Arguments(call))
	if replacement == "" {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{Start: start(call), End: call.Expression().End(), NewText: replacement}},
		Note:  "A literal argument says whether the buffer is allocated or copied, so the explicit factory means the same thing.",
	}
}

// urlBindings are the names bound to the `url` module itself, and the names bound to its `parse` export.
type urlBindings struct {
	modules      map[string]bool
	parsers      map[string]bool
	allowRequire bool
}

// simpleHttpURL: simple ASCII DNS names ending in a letter-led label exclude IPv6 and alternate IPv4 spellings. The
// restricted path alphabet avoids legacy escaping, so its value can be inferred from the text.
var simpleHttpURL = regexp.MustCompile(`^(https?)://((?:[a-z0-9-]+\.)*[a-z][a-z0-9-]*)(:\d+)?(/[a-zA-Z0-9._~/-]*)?$`)

const legacyHostnameLimit = 255

func isURLModuleRequire(node *ast.Node) bool {
	if !ast.IsCallExpression(node) || !ast.IsIdentifier(node.Expression()) || node.Expression().Text() != "require" {
		return false
	}
	arguments := tsx.Arguments(node)
	return len(arguments) == 1 && ast.IsStringLiteralLike(arguments[0]) && slices.Contains(urlModules, arguments[0].Text())
}

func declaredNameNode(node *ast.Node) *ast.Node {
	switch node.Kind {
	case ast.KindImportSpecifier, ast.KindImportClause, ast.KindNamespaceImport, ast.KindImportEqualsDeclaration,
		ast.KindVariableDeclaration, ast.KindParameter, ast.KindBindingElement, ast.KindFunctionDeclaration,
		ast.KindFunctionExpression, ast.KindClassDeclaration, ast.KindClassExpression, ast.KindEnumDeclaration,
		ast.KindModuleDeclaration:
		return node.Name()
	}
	return nil
}

func addURLImport(declaration *ast.Node, bindings *urlBindings) {
	clause := declaration.AsImportDeclaration().ImportClause
	if clause == nil || clause.IsTypeOnly() {
		return
	}
	if name := clause.Name(); name != nil {
		bindings.modules[name.Text()] = true
	}
	named := clause.AsImportClause().NamedBindings
	if named != nil && named.Kind == ast.KindNamespaceImport {
		bindings.modules[named.Name().Text()] = true
	}
	if named == nil || named.Kind != ast.KindNamedImports {
		return
	}
	for _, element := range named.Elements() {
		if !element.IsTypeOnly() && element.PropertyNameOrName().Text() == "parse" {
			bindings.parsers[element.Name().Text()] = true
		}
	}
}

func addURLRequire(name *ast.Node, bindings *urlBindings) {
	if ast.IsIdentifier(name) {
		bindings.modules[name.Text()] = true
	}
	if !ast.IsObjectBindingPattern(name) {
		return
	}
	for _, element := range name.AsBindingPattern().Elements.Nodes {
		source := element.PropertyNameOrName()
		if ast.IsIdentifier(element.Name()) && ast.IsIdentifier(source) && source.Text() == "parse" {
			bindings.parsers[element.Name().Text()] = true
		}
	}
}

func outsideParentheses(node *ast.Node) *ast.Node {
	for node.Parent != nil && node.Parent.Kind == ast.KindParenthesizedExpression {
		node = node.Parent
	}
	return node
}

func isWrite(node *ast.Node) bool {
	target := outsideParentheses(node)
	return ast.IsAssignmentTarget(target) || (target.Parent != nil && target.Parent.Kind == ast.KindDeleteExpression)
}

func recordWrite(node *ast.Node, written map[string]bool, parserWriteReceivers *[]*ast.Node) {
	if ast.IsIdentifier(node) && isWrite(node) {
		written[node.Text()] = true
		return
	}
	access := ast.IsElementAccessExpression(node) || (ast.IsPropertyAccessExpression(node) && node.Name().Text() == "parse")
	if !access || !isWrite(node) {
		return
	}
	receiver := node.Expression()
	for receiver.Kind == ast.KindParenthesizedExpression {
		receiver = receiver.Expression()
	}
	*parserWriteReceivers = append(*parserWriteReceivers, receiver)
}

// urlBindingsOf: a name declared a second time anywhere (a parameter or local that shadows the binding) is not
// trusted to mean the module, as there is no type checker to tell the two apart. Nil where the TS returns undefined.
func urlBindingsOf(source *ast.SourceFile) *urlBindings {
	imported := &urlBindings{modules: map[string]bool{}, parsers: map[string]bool{}}
	required := &urlBindings{modules: map[string]bool{}, parsers: map[string]bool{}, allowRequire: true}
	requiredModuleNames := map[string]bool{}
	declarationCounts := map[string]int{}
	written := map[string]bool{}
	var parserWriteReceivers []*ast.Node
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		recordWrite(node, written, &parserWriteReceivers)
		if name := declaredNameNode(node); name != nil && ast.IsIdentifier(name) {
			declarationCounts[name.Text()]++
		}
		if node.Kind == ast.KindImportDeclaration && ast.IsStringLiteral(node.AsImportDeclaration().ModuleSpecifier) {
			if slices.Contains(urlModules, node.AsImportDeclaration().ModuleSpecifier.Text()) {
				addURLImport(node, imported)
			}
		} else if ast.IsVariableDeclaration(node) && node.Initializer() != nil && isURLModuleRequire(node.Initializer()) {
			if ast.IsIdentifier(node.Name()) {
				requiredModuleNames[node.Name().Text()] = true
			}
			if node.Parent.Flags&ast.NodeFlagsConst != 0 {
				addURLRequire(node.Name(), required)
			}
		}
	})
	if _, declared := declarationCounts["URL"]; declared || written["URL"] {
		return nil
	}
	_, requireDeclared := declarationCounts["require"]
	allowRequire := !requireDeclared && !written["require"]
	// Both module specifiers can reach the same parser, including a call through a different binding.
	for _, receiver := range parserWriteReceivers {
		if ast.IsIdentifier(receiver) {
			if imported.modules[receiver.Text()] || requiredModuleNames[receiver.Text()] {
				return nil
			}
		} else if isURLModuleRequire(receiver) {
			return nil
		}
	}
	trusted := func(name string) bool { return declarationCounts[name] == 1 && !written[name] }
	bindings := &urlBindings{modules: map[string]bool{}, parsers: map[string]bool{}, allowRequire: allowRequire}
	for name := range imported.modules {
		if trusted(name) {
			bindings.modules[name] = true
		}
	}
	for name := range imported.parsers {
		if trusted(name) {
			bindings.parsers[name] = true
		}
	}
	if allowRequire {
		for name := range required.modules {
			if trusted(name) {
				bindings.modules[name] = true
			}
		}
		for name := range required.parsers {
			if trusted(name) {
				bindings.parsers[name] = true
			}
		}
	}
	return bindings
}

func callsURLParse(call *ast.Node, bindings *urlBindings) bool {
	callee := call.Expression()
	if ast.IsIdentifier(callee) {
		return bindings.parsers[callee.Text()]
	}
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "parse" {
		return false
	}
	receiver := callee.Expression()
	if ast.IsIdentifier(receiver) {
		return bindings.modules[receiver.Text()]
	}
	return bindings.allowRequire && isURLModuleRequire(receiver)
}

// readField is the property read from the call's result; "" where the TS returns undefined.
func readField(call *ast.Node) string {
	result := outsideParentheses(call)
	read := result.Parent
	if read == nil || !ast.IsPropertyAccessExpression(read) || read.Expression() != result || isWrite(read) {
		return ""
	}
	return read.Name().Text()
}

// whatwgSimpleURL is `new URL(input)` for the inputs simpleHttpURL accepts: host and pathname as the WHATWG parser
// serializes them; false where URL.canParse is false. Hostnames with a punycode label are declined (false), since
// their validity depends on the IDNA tables.
func whatwgSimpleURL(scheme string, hostname string, port string, pathname string) (host string, path string, ok bool) {
	for _, label := range strings.Split(hostname, ".") {
		if strings.HasPrefix(label, "xn--") {
			return "", "", false
		}
	}
	host = hostname
	if port != "" {
		digits := strings.TrimLeft(port[1:], "0")
		value := 0
		if digits != "" {
			if len(digits) > 5 {
				return "", "", false
			}
			value, _ = strconv.Atoi(digits)
			if value > 65535 {
				return "", "", false
			}
		}
		if !(scheme == "http" && value == 80) && !(scheme == "https" && value == 443) {
			host += ":" + strconv.Itoa(value)
		}
	}
	return host, normalizePath(pathname), true
}

// normalizePath is the WHATWG path state for a special URL whose path holds only unreserved characters and `/`:
// `.` segments are dropped and `..` segments remove the previous one.
func normalizePath(pathname string) string {
	segments := strings.Split(pathname[1:], "/")
	var path []string
	for index, segment := range segments {
		last := index == len(segments)-1
		switch segment {
		case "..":
			if len(path) > 0 {
				path = path[:len(path)-1]
			}
			if last {
				path = append(path, "")
			}
		case ".":
			if last {
				path = append(path, "")
			}
		default:
			path = append(path, segment)
		}
	}
	return "/" + strings.Join(path, "/")
}

func preservesReadField(argument *ast.Node, field string) bool {
	if field == "" || !ast.IsStringLiteralLike(argument) {
		return false
	}
	input := argument.Text()
	parts := simpleHttpURL.FindStringSubmatch(input)
	if parts == nil {
		return false
	}
	scheme, hostname, port, pathname := parts[1], parts[2], parts[3], parts[4]
	if pathname == "" {
		pathname = "/"
	}
	if len(hostname) > legacyHostnameLimit {
		return false
	}
	host, path, ok := whatwgSimpleURL(scheme, hostname, port, pathname)
	if !ok {
		return false
	}
	switch field {
	case "href":
		return scheme+"://"+host+path == scheme+"://"+hostname+port+pathname
	case "protocol":
		return true
	case "host":
		return host == hostname+port
	case "hostname":
		return true
	case "pathname":
		return path == pathname
	}
	return false
}

func replaceURLParse(input sitefix.Input) *sitefix.Result {
	bindings := urlBindingsOf(input.File.Source)
	if bindings == nil {
		return nil
	}
	call := flaggedCall(input, func(candidate *ast.Node) bool {
		return ast.IsCallExpression(candidate) && callsURLParse(candidate, bindings)
	})
	if call == nil || ast.IsOptionalChain(call) || call.TypeArgumentList() != nil || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	if !preservesReadField(tsx.Arguments(call)[0], readField(call)) {
		return nil
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{{Start: start(call), End: call.Expression().End(), NewText: "new URL"}},
		RequiresReview: true,
		Note:           "The simple HTTP(S) URL literal produces the same value for the property being read.",
	}
}

// deprecatedNodeAPI: each rewrite checks the flagged code's own shape, a `new Buffer` or a `url.parse` call, so the
// choice never depends on the finding's wording.
func (r *run) deprecatedNodeAPI(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	if result := replaceBufferConstruction(input); result != nil {
		return result
	}
	return replaceURLParse(input)
}
