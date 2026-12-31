package coreboundary

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxExpressionDepth = 12

// A relative URL that does not start with a scheme or a slash.
var absoluteUrlText = jsre.MustCompile(`^(?:[a-z][a-z\d+.-]*:|[\\/])`, "i")

// manifestFileName is `/(?:^|[\\/])package\.json$/`; Go's regexp is exact here, the pattern has no class, assertion or
// dot other than the escaped one.
var manifestFileName = regexp.MustCompile(`(?:^|[\\/])package\.json$`)

func nodeExport(expression *ast.Node, module string, typeChecker *checker.Checker) (string, bool) {
	member := sharedmisc.UnwrapExpression(expression)
	owner := member
	if ast.IsPropertyAccessExpression(member) {
		owner = sharedmisc.UnwrapExpression(expressionOf(member))
	}
	includeNamespaceImports, allowRequire := true, true
	binding := coresyntaxast.ResolveImportedBinding(owner, typeChecker, &coresyntaxast.ImportBindingOptions{
		IncludeNamespaceImports: &includeNamespaceImports,
		AllowRequire:            &allowRequire,
	})
	if binding == nil || strings.TrimPrefix(binding.Module, "node:") != module {
		return "", false
	}
	if !ast.IsPropertyAccessExpression(member) {
		if binding.Exported == nil {
			return "", false
		}
		return *binding.Exported, true
	}
	if binding.Exported != nil && (*binding.Exported == "*" || *binding.Exported == "default") {
		return member.Name().Text(), true
	}
	return "", false
}

func importMetaUrl(expression *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if !ast.IsPropertyAccessExpression(value) || value.Name().Text() != "url" || !ast.IsMetaProperty(expressionOf(value)) {
		return false
	}
	meta := expressionOf(value)
	return meta.AsMetaProperty().KeywordToken == ast.KindImportKeyword && meta.Name().Text() == "meta"
}

// The paths of this file stand for what node:path and node:url make of them on the machine that scans; the rest of the
// engine keeps forward slashes, so every path here has forward slashes and a drive letter is a root.

// splitPathRoot splits a path into its root ("/", "C:/" or "") and the rest.
func splitPathRoot(path string) (string, string) {
	if len(path) >= 3 && startsWithDriveLetter(path) && path[2] == '/' {
		return path[:3], path[3:]
	}
	if strings.HasPrefix(path, "/") {
		return "/", path[1:]
	}
	return "", path
}

// pathDirname is path.dirname.
func pathDirname(path string) string {
	root, rest := splitPathRoot(path)
	rest = strings.TrimRight(rest, "/")
	if rest == "" {
		if root == "" {
			return "."
		}
		return root
	}
	index := strings.LastIndex(rest, "/")
	if index < 0 {
		if root == "" {
			return "."
		}
		return root
	}
	return root + rest[:index]
}

// pathNormalize is path.normalize without the trailing slash of the input.
func pathNormalize(path string) string {
	root, rest := splitPathRoot(path)
	segments := []string{}
	for segment := range strings.SplitSeq(rest, "/") {
		switch segment {
		case "", ".":
		case "..":
			if len(segments) > 0 && segments[len(segments)-1] != ".." {
				segments = segments[:len(segments)-1]
			} else if root == "" {
				segments = append(segments, "..")
			}
		default:
			segments = append(segments, segment)
		}
	}
	normalized := root + strings.Join(segments, "/")
	if normalized == "" {
		return "."
	}
	return normalized
}

// pathJoin is path.join(base, ...segments).
func pathJoin(base string, segments []string) string {
	joined := base
	for _, segment := range segments {
		if segment != "" {
			joined += "/" + segment
		}
	}
	normalized := pathNormalize(joined)
	if strings.HasSuffix(joined, "/") && !strings.HasSuffix(normalized, "/") {
		normalized += "/"
	}
	return normalized
}

// pathResolve is path.resolve(base, ...segments) for an absolute base and relative segments.
func pathResolve(base string, segments []string) string {
	joined := base
	for _, segment := range segments {
		if segment != "" {
			joined += "/" + segment
		}
	}
	return pathNormalize(joined)
}

// pathIsAbsolute is path.isAbsolute for the machine the baseline runs on (win32 also takes a backslash).
func pathIsAbsolute(path string) bool {
	return strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`)
}

// startsWithDriveLetter is `/^[A-Za-z]:/.test(text)`.
func startsWithDriveLetter(text string) bool {
	return len(text) >= 2 && ((text[0] >= 'a' && text[0] <= 'z') || (text[0] >= 'A' && text[0] <= 'Z')) && text[1] == ':'
}

// fileUrlPath is `fileURLToPath(new URL(relative, pathToFileURL(fileName)))`; ok is false where one of them throws.
func fileUrlPath(relative string, fileName string) (string, bool) {
	cleaned := strings.Map(func(character rune) rune {
		if character == '\t' || character == '\n' || character == '\r' {
			return -1
		}
		return character
	}, relative)
	cleaned = strings.ReplaceAll(cleaned, `\`, "/")
	if index := strings.IndexByte(cleaned, '#'); index >= 0 {
		cleaned = cleaned[:index]
	}
	if index := strings.IndexByte(cleaned, '?'); index >= 0 {
		cleaned = cleaned[:index]
	}
	if cleaned == "" {
		return fileName, true
	}
	root, rest := splitPathRoot(fileName)
	segments := []string{}
	if directory := strings.Split(rest, "/"); len(directory) > 1 {
		segments = append(segments, directory[:len(directory)-1]...)
	}
	parts := strings.Split(cleaned, "/")
	for index, part := range parts {
		lower := strings.ToLower(part)
		last := index == len(parts)-1
		switch lower {
		case "..", ".%2e", "%2e.", "%2e%2e":
			if len(segments) > 0 {
				segments = segments[:len(segments)-1]
			}
			if last {
				segments = append(segments, "")
			}
		case ".", "%2e":
			if last {
				segments = append(segments, "")
			}
		default:
			if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
				return "", false
			}
			decoded, ok := jskit.DecodeURIComponent(part)
			if !ok {
				return "", false
			}
			segments = append(segments, decoded)
		}
	}
	return root + strings.Join(segments, "/"), true
}

func relativeUrlPath(value *ast.Node, typeChecker *checker.Checker) (string, bool) {
	arguments := tsx.Arguments(value)
	if len(arguments) != 2 {
		return "", false
	}
	if !coresyntaxast.IsUnshadowedGlobal(expressionOf(value), "URL", typeChecker) {
		if exported, ok := nodeExport(expressionOf(value), "url", typeChecker); !ok || exported != "URL" {
			return "", false
		}
	}
	relative, base := sharedmisc.UnwrapExpression(arguments[0]), sharedmisc.UnwrapExpression(arguments[1])
	if !ast.IsStringLiteralLike(relative) || !importMetaUrl(base) {
		return "", false
	}
	if absoluteUrlText.Test(relative.Text()) {
		return "", false
	}
	return fileUrlPath(relative.Text(), ast.GetSourceFileOfNode(value).FileName())
}

func sourcePathCall(value *ast.Node, typeChecker *checker.Checker, depth int) (string, bool) {
	filename := ast.GetSourceFileOfNode(value).FileName()
	arguments := tsx.Arguments(value)
	if len(arguments) == 0 {
		return "", false
	}
	fromSource := func(argument *ast.Node) (string, bool) {
		return SourceRelativePath(argument, typeChecker, depth+1)
	}
	first, remaining := arguments[0], arguments[1:]
	if exported, ok := nodeExport(expressionOf(value), "url", typeChecker); ok && exported == "fileURLToPath" && len(remaining) == 0 {
		if importMetaUrl(first) {
			return filename, true
		}
		return fromSource(first)
	}
	operation, ok := nodeExport(expressionOf(value), "path", typeChecker)
	if !ok || (operation != "dirname" && operation != "join" && operation != "resolve") {
		return "", false
	}
	base, hasBase := fromSource(first)
	if !hasBase || base == "" {
		return "", false
	}
	if operation == "dirname" {
		if len(remaining) == 0 {
			return pathDirname(base), true
		}
		return "", false
	}
	segments := []string{}
	for _, argument := range remaining {
		segment := sharedmisc.UnwrapExpression(argument)
		if !ast.IsStringLiteralLike(segment) || pathIsAbsolute(segment.Text()) || startsWithDriveLetter(segment.Text()) {
			return "", false
		}
		segments = append(segments, segment.Text())
	}
	if operation == "join" {
		return pathJoin(base, segments), true
	}
	return pathResolve(base, segments), true
}

// SourceRelativePath ports sourceRelativePath; depth is the TS default parameter (0 for a first call).
func SourceRelativePath(expression *ast.Node, typeChecker *checker.Checker, depth int) (string, bool) {
	value := sharedmisc.UnwrapExpression(expression)
	if depth >= maxExpressionDepth {
		return "", false
	}
	filename := ast.GetSourceFileOfNode(value).FileName()
	if coresyntaxast.IsUnshadowedGlobal(value, "__filename", typeChecker) {
		return filename, true
	}
	if coresyntaxast.IsUnshadowedGlobal(value, "__dirname", typeChecker) {
		return pathDirname(filename), true
	}
	if ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		if initializer == nil {
			return "", false
		}
		return SourceRelativePath(initializer, typeChecker, depth+1)
	}
	if ast.IsNewExpression(value) {
		return relativeUrlPath(value, typeChecker)
	}
	if ast.IsCallExpression(value) {
		return sourcePathCall(value, typeChecker, depth)
	}
	return "", false
}

// The file a path expression names: the first argument of `new URL(...)`, the last of `path.join(...)`.
func namesManifest(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if depth >= maxExpressionDepth {
		return false
	}
	if ast.IsStringLiteralLike(value) {
		return manifestFileName.MatchString(value.Text())
	}
	if ast.IsTemplateExpression(value) {
		spans := value.AsTemplateExpression().TemplateSpans.Nodes
		return len(spans) > 0 && manifestFileName.MatchString(spans[len(spans)-1].AsTemplateSpan().Literal.Text())
	}
	if ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		return initializer != nil && namesManifest(initializer, typeChecker, depth+1)
	}
	if ast.IsNewExpression(value) {
		arguments := tsx.Arguments(value)
		return len(arguments) > 0 && namesManifest(arguments[0], typeChecker, depth+1)
	}
	if ast.IsCallExpression(value) {
		arguments := tsx.Arguments(value)
		return len(arguments) > 0 && namesManifest(arguments[len(arguments)-1], typeChecker, depth+1)
	}
	return false
}

func readsNodeFile(callee *ast.Node, typeChecker *checker.Checker) bool {
	if exported, ok := nodeExport(callee, "fs", typeChecker); ok && exported == "readFileSync" {
		return true
	}
	if exported, ok := nodeExport(callee, "fs/promises", typeChecker); ok && exported == "readFile" {
		return true
	}
	member := sharedmisc.UnwrapExpression(callee)
	if !ast.IsPropertyAccessExpression(member) || member.Name().Text() != "readFile" {
		return false
	}
	exported, ok := nodeExport(expressionOf(member), "fs", typeChecker)
	return ok && exported == "promises"
}

// readFunctionName returns false where the TS returns undefined.
func readFunctionName(callee *ast.Node) (string, bool) {
	value := sharedmisc.UnwrapExpression(callee)
	if ast.IsIdentifier(value) {
		return value.Text(), true
	}
	if ast.IsPropertyAccessExpression(value) {
		return value.Name().Text(), true
	}
	return "", false
}

type manifestReadResult struct {
	path *ast.Node
	// Only Node's own file reads are compared with the file on disk; another reader may not return it.
	fromNodeFs bool
}

// The path argument of `readFileSync(path)` or `await readFile(path)` when that path names a package.json.
// The read may sit one const away, as in `const raw = readFileSync(path); JSON.parse(raw)`. Nil where the TS returns
// undefined.
func manifestRead(expression *ast.Node, typeChecker *checker.Checker) *manifestReadResult {
	read := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(read) {
		initializer := sharedmisc.ConstInitializer(read, typeChecker)
		if initializer == nil {
			return nil
		}
		read = sharedmisc.UnwrapExpression(initializer)
	}
	if ast.IsAwaitExpression(read) {
		read = sharedmisc.UnwrapExpression(expressionOf(read))
	}
	if !ast.IsCallExpression(read) || len(tsx.Arguments(read)) == 0 {
		return nil
	}
	// Node's readers are recognized by binding, so an aliased import still counts.
	fromNodeFs := readsNodeFile(expressionOf(read), typeChecker)
	name, _ := readFunctionName(expressionOf(read))
	if !fromNodeFs && name != "readFileSync" && name != "readFile" {
		return nil
	}
	if !namesManifest(tsx.Arguments(read)[0], typeChecker, 0) {
		return nil
	}
	return &manifestReadResult{path: tsx.Arguments(read)[0], fromNodeFs: fromNodeFs}
}

// recordedReceiver returns nil where the TS returns undefined. A nil keys is the omitted argument.
func recordedReceiver(access *ast.Node, keys *[]string) *ast.Node {
	if keys == nil {
		return expressionOf(access)
	}
	if accessQuestionDot(access) != nil {
		return nil
	}
	key, ok := coresyntaxast.StaticMemberName(access)
	if !ok {
		return nil
	}
	*keys = append([]string{key}, *keys...)
	return expressionOf(access)
}

// parsedOrigin returns nil where the TS returns undefined. A nil keys is the omitted argument.
func parsedOrigin(expression *ast.Node, typeChecker *checker.Checker, keys *[]string) *ast.Node {
	value := expression
	for depth := 0; depth < maxExpressionDepth; depth++ {
		value = sharedmisc.UnwrapExpression(value)
		if ast.IsIdentifier(value) {
			initializer := sharedmisc.ConstInitializer(value, typeChecker)
			if initializer == nil {
				return nil
			}
			value = initializer
		} else if coreresource.IsAccess(value) {
			receiver := recordedReceiver(value, keys)
			if receiver == nil {
				return nil
			}
			value = receiver
		} else {
			break
		}
	}
	if !ast.IsCallExpression(value) || len(tsx.Arguments(value)) != 1 {
		return nil
	}
	parse := sharedmisc.UnwrapExpression(expressionOf(value))
	if ast.IsPropertyAccessExpression(parse) &&
		parse.Name().Text() == "parse" &&
		coresyntaxast.IsUnshadowedGlobal(expressionOf(parse), "JSON", typeChecker) {
		return value
	}
	return nil
}

func assignmentTargets(left *ast.Node) []*ast.Node {
	targets := []*ast.Node{}
	pending := []*ast.Node{left}
	for len(pending) > 0 {
		candidate := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		target := sharedmisc.UnwrapExpression(candidate)
		if coreresource.IsAccess(target) {
			targets = append(targets, target)
		} else if ast.IsArrayLiteralExpression(target) {
			pending = append(pending, target.Elements()...)
		} else if ast.IsObjectLiteralExpression(target) {
			pending = append(pending, target.Properties()...)
		} else if ast.IsPropertyAssignment(target) {
			pending = append(pending, target.Initializer())
		} else if ast.IsSpreadElement(target) || ast.IsSpreadAssignment(target) {
			pending = append(pending, target.Expression())
		}
		// Default-value assignments are visited separately as binary expressions.
	}
	return targets
}

func writtenExpressions(node *ast.Node) []*ast.Node {
	if ast.IsBinaryExpression(node) && coreresource.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		return assignmentTargets(node.AsBinaryExpression().Left)
	}
	if ast.IsDeleteExpression(node) {
		return []*ast.Node{expressionOf(node)}
	}
	if ast.IsPrefixUnaryExpression(node) {
		operator := node.AsPrefixUnaryExpression().Operator
		if operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
			return []*ast.Node{node.AsPrefixUnaryExpression().Operand}
		}
	}
	if ast.IsPostfixUnaryExpression(node) {
		operator := node.AsPostfixUnaryExpression().Operator
		if operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
			return []*ast.Node{node.AsPostfixUnaryExpression().Operand}
		}
	}
	return nil
}

func storedExpressions(node *ast.Node) []*ast.Node {
	if ast.IsBinaryExpression(node) && coreresource.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		return []*ast.Node{node.AsBinaryExpression().Right}
	}
	if ast.IsPropertyAssignment(node) {
		return []*ast.Node{node.Initializer()}
	}
	if ast.IsShorthandPropertyAssignment(node) {
		return []*ast.Node{node.Name()}
	}
	if ast.IsArrayLiteralExpression(node) {
		return node.Elements()
	}
	if ast.IsSpreadAssignment(node) || ast.IsExportAssignment(node) {
		return []*ast.Node{node.Expression()}
	}
	if ast.IsReturnStatement(node) || ast.IsYieldExpression(node) {
		if node.Expression() != nil {
			return []*ast.Node{node.Expression()}
		}
		return nil
	}
	if ast.IsArrowFunction(node) && !ast.IsBlock(node.Body()) {
		return []*ast.Node{node.Body()}
	}
	if !ast.IsVariableDeclaration(node) || node.Initializer() == nil {
		return nil
	}
	declarationList := tsx.Parent(node)
	parent := tsx.Parent(declarationList)
	exported := false
	if ast.IsVariableStatement(parent) && parent.Modifiers() != nil {
		for _, modifier := range parent.Modifiers().Nodes {
			if modifier.Kind == ast.KindExportKeyword {
				exported = true
			}
		}
	}
	if exported || !ast.IsIdentifier(node.Name()) || !coresyntaxast.HasBitFlag(declarationList.Flags, ast.NodeFlagsConst) {
		return []*ast.Node{node.Initializer()}
	}
	return nil
}

var nonMutatingMemberCalls = map[string]bool{
	"join":        true,
	"includes":    true,
	"indexOf":     true,
	"lastIndexOf": true,
	"slice":       true,
	"at":          true,
	"concat":      true,
	"keys":        true,
	"values":      true,
	"entries":     true,
	"split":       true,
	"trim":        true,
	"toLowerCase": true,
	"toUpperCase": true,
	"startsWith":  true,
	"endsWith":    true,
	"replace":     true,
	"replaceAll":  true,
	"match":       true,
}

var nonMutatingGlobalCalls = []struct {
	globalName string
	methods    map[string]bool
}{
	{"Object", map[string]bool{"keys": true, "values": true, "entries": true}},
	{"JSON", map[string]bool{"stringify": true}},
	{"Array", map[string]bool{"isArray": true}},
}

func isNonMutatingGlobalCall(callee *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	method := callee.Name().Text()
	receiver := sharedmisc.UnwrapExpression(expressionOf(callee))
	for _, entry := range nonMutatingGlobalCalls {
		if entry.methods[method] && coresyntaxast.IsUnshadowedGlobal(receiver, entry.globalName, typeChecker) {
			return true
		}
	}
	return false
}

func escapingExpressions(node *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	if !ast.IsCallExpression(node) && !ast.IsNewExpression(node) {
		return storedExpressions(node)
	}
	callee := sharedmisc.UnwrapExpression(expressionOf(node))
	argumentsList := tsx.Arguments(node)
	if ast.IsCallExpression(node) && isNonMutatingGlobalCall(callee, typeChecker) {
		return nil
	}
	if !coreresource.IsAccess(callee) {
		return argumentsList
	}
	if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(callee) && nonMutatingMemberCalls[callee.Name().Text()] {
		return argumentsList
	}
	return append([]*ast.Node{expressionOf(callee)}, argumentsList...)
}

// namedExportValue returns nil where the TS returns undefined.
func namedExportValue(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsExportSpecifier(node) || node.AsExportSpecifier().IsTypeOnly {
		return nil
	}
	statement := tsx.Parent(tsx.Parent(node))
	if statement.AsExportDeclaration().IsTypeOnly || statement.AsExportDeclaration().ModuleSpecifier != nil {
		return nil
	}
	name := node.AsExportSpecifier().PropertyName
	if name == nil {
		name = node.Name()
	}
	symbol := typeChecker.ResolveName(name.Text(), node, ast.SymbolFlagsValue, true)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		return declaration.Initializer()
	}
	return nil
}

type manifestUse struct {
	node            *ast.Node
	escapedField    []string
	hasEscapedField bool
	// The keys a write or delete names below the parsed value: `manifest.main = x` writes ['main'].
	writtenField    []string
	hasWrittenField bool
}

func possibleOriginExpressions(value *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	if ast.IsIdentifier(value) {
		if initializer := sharedmisc.ConstInitializer(value, typeChecker); initializer != nil {
			return []*ast.Node{initializer}
		}
		return nil
	}
	if coreresource.IsAccess(value) {
		return []*ast.Node{expressionOf(value)}
	}
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		return []*ast.Node{conditional.WhenTrue, conditional.WhenFalse}
	}
	if !ast.IsBinaryExpression(value) {
		return nil
	}
	binary := value.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		// Only the right result can be an object because the left result must be falsy.
		return []*ast.Node{binary.Right}
	case ast.KindBarBarToken, ast.KindQuestionQuestionToken:
		return []*ast.Node{binary.Left, binary.Right}
	case ast.KindCommaToken:
		return []*ast.Node{binary.Right}
	}
	return nil
}

func traceManifestUse(
	expression *ast.Node,
	typeChecker *checker.Checker,
	escape bool,
	report func(origin *ast.Node, escapedField []string, hasEscapedField bool),
	depth int,
) {
	if depth >= maxExpressionDepth {
		return
	}
	spread := expression
	if ast.IsSpreadElement(expression) {
		spread = expression.Expression()
	}
	value := sharedmisc.UnwrapExpression(spread)
	keys := []string{}
	var fieldOrigin *ast.Node
	if escape {
		fieldOrigin = parsedOrigin(value, typeChecker, &keys)
	}
	origin := fieldOrigin
	if origin == nil {
		origin = parsedOrigin(value, typeChecker, nil)
	}
	if origin != nil {
		if fieldOrigin != nil {
			report(origin, keys, true)
		} else {
			report(origin, nil, false)
		}
		return
	}
	for _, possible := range possibleOriginExpressions(value, typeChecker) {
		traceManifestUse(possible, typeChecker, escape, report, depth+1)
	}
}

func possibleMutations(sourceFile *ast.SourceFile, typeChecker *checker.Checker) map[int][]manifestUse {
	mutations := map[int][]manifestUse{}
	addUse := func(origin *ast.Node, use manifestUse) {
		mutations[origin.Pos()] = append(mutations[origin.Pos()], use)
	}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		record := func(expression *ast.Node, escape bool) {
			traceManifestUse(expression, typeChecker, escape, func(origin *ast.Node, escapedField []string, hasEscapedField bool) {
				addUse(origin, manifestUse{node: node, escapedField: escapedField, hasEscapedField: hasEscapedField})
			}, 0)
		}
		for _, written := range writtenExpressions(node) {
			writtenField := []string{}
			origin := parsedOrigin(written, typeChecker, &writtenField)
			if origin != nil {
				addUse(origin, manifestUse{node: node, writtenField: writtenField, hasWrittenField: true})
			} else {
				record(written, false)
			}
		}
		if exported := namedExportValue(node, typeChecker); exported != nil {
			record(exported, true)
		}
		for _, escaped := range escapingExpressions(node, typeChecker) {
			record(escaped, true)
		}
		return false
	}, nil)
	return mutations
}

func inLaterStatement(access *ast.Node, functionNode *ast.Node) bool {
	return tsx.FindAncestor(access, func(node *ast.Node) bool {
		block := tsx.Parent(node)
		return block != nil &&
			(ast.IsBlock(block) || ast.IsSourceFile(block) || ast.IsModuleBlock(block)) &&
			node.End() <= functionNode.Pos() &&
			functionNode.End() <= block.End()
	}) != nil
}

func couldPrecede(mutation *ast.Node, access *ast.Node, origin *ast.Node) bool {
	if mutation.End() <= access.Pos() {
		return true
	}
	scope := tsx.FindAncestor(access, ast.IsFunctionLike)
	mutationScope := tsx.FindAncestor(mutation, ast.IsFunctionLike)
	if scope != mutationScope {
		// Only the outermost function inside the access's scope determines when the
		// mutation could run. A hoisted declaration can create nested functions early.
		for mutationScope != nil {
			enclosing := tsx.FindAncestor(tsx.Parent(mutationScope), ast.IsFunctionLike)
			if enclosing == scope {
				break
			}
			mutationScope = enclosing
		}
		if mutationScope == nil ||
			!(ast.IsArrowFunction(mutationScope) || ast.IsFunctionExpression(mutationScope)) ||
			!inLaterStatement(access, mutationScope) {
			return true
		}
	}
	// A previous invocation or iteration may have reached a later mutation.
	if scope != nil && scope != tsx.FindAncestor(origin, ast.IsFunctionLike) {
		return true
	}
	return tsx.FindAncestor(access, func(ancestor *ast.Node) bool {
		return ast.IsIterationStatement(ancestor, false) && ancestor.Pos() <= mutation.Pos() && mutation.End() <= ancestor.End()
	}) != nil
}

// jsFunction stands for a function a property lookup finds on a built-in prototype.
type jsFunction struct{}

var objectPrototypeMembers = map[string]bool{
	"constructor": true, "hasOwnProperty": true, "isPrototypeOf": true, "propertyIsEnumerable": true,
	"toLocaleString": true, "toString": true, "valueOf": true, "__defineGetter__": true, "__defineSetter__": true,
	"__lookupGetter__": true, "__lookupSetter__": true,
}

var stringPrototypeMembers = map[string]bool{
	"anchor": true, "at": true, "big": true, "blink": true, "bold": true, "charAt": true, "charCodeAt": true,
	"codePointAt": true, "concat": true, "endsWith": true, "fixed": true, "fontcolor": true, "fontsize": true,
	"includes": true, "indexOf": true, "isWellFormed": true, "italics": true, "lastIndexOf": true, "link": true,
	"localeCompare": true, "match": true, "matchAll": true, "normalize": true, "padEnd": true, "padStart": true,
	"repeat": true, "replace": true, "replaceAll": true, "search": true, "slice": true, "small": true, "split": true,
	"startsWith": true, "strike": true, "sub": true, "substr": true, "substring": true, "sup": true,
	"toLocaleLowerCase": true, "toLocaleUpperCase": true, "toLowerCase": true, "toUpperCase": true,
	"toWellFormed": true, "trim": true, "trimEnd": true, "trimLeft": true, "trimRight": true, "trimStart": true,
}

var arrayPrototypeMembers = map[string]bool{
	"at": true, "concat": true, "copyWithin": true, "entries": true, "every": true, "fill": true, "filter": true,
	"find": true, "findIndex": true, "findLast": true, "findLastIndex": true, "flat": true, "flatMap": true,
	"forEach": true, "includes": true, "indexOf": true, "join": true, "keys": true, "lastIndexOf": true, "map": true,
	"pop": true, "push": true, "reduce": true, "reduceRight": true, "reverse": true, "shift": true, "slice": true,
	"some": true, "sort": true, "splice": true, "toReversed": true, "toSorted": true, "toSpliced": true,
	"unshift": true, "values": true, "with": true,
}

var numberPrototypeMembers = map[string]bool{
	"toExponential": true, "toFixed": true, "toPrecision": true,
}

// arrayIndex is the position a property key names as an array index, as `'0'` does.
func arrayIndex(key string) (int, bool) {
	index, err := strconv.Atoi(key)
	if err != nil || index < 0 || strconv.Itoa(index) != key {
		return 0, false
	}
	return index, true
}

// boxedMember is `key in Object(field)` and `Reflect.get(Object(field), key)` for a field that is not a plain object.
func boxedMember(field any, key string) (any, bool) {
	switch value := field.(type) {
	case string:
		if key == "length" {
			return float64(jskit.Length(value)), true
		}
		if index, ok := arrayIndex(key); ok && index < jskit.Length(value) {
			return jskit.CharAt(value, index), true
		}
		if stringPrototypeMembers[key] {
			return jsFunction{}, true
		}
	case []any:
		if key == "length" {
			return float64(len(value)), true
		}
		if index, ok := arrayIndex(key); ok && index < len(value) {
			return value[index], true
		}
		if arrayPrototypeMembers[key] {
			return jsFunction{}, true
		}
	case float64:
		if numberPrototypeMembers[key] {
			return jsFunction{}, true
		}
	}
	if objectPrototypeMembers[key] {
		return jsFunction{}, true
	}
	return nil, false
}

// verifiedField returns the value the keys reach in the parsed manifest; ok is false where the TS returns undefined
// (a JSON null is a defined nil).
func verifiedField(field any, keys []string) (any, bool) {
	for _, key := range keys {
		if field == nil {
			return nil, false
		}
		object, isObject := field.(map[string]any)
		array, isArray := field.([]any)
		if isObject {
			member, has := object[key]
			if !has {
				return nil, false
			}
			field = member
			continue
		}
		if isArray {
			if index, ok := arrayIndex(key); ok && index < len(array) {
				field = array[index]
				continue
			}
			if key == "length" {
				field = float64(len(array))
				continue
			}
		}
		member, found := boxedMember(field, key)
		if !found {
			return nil, false
		}
		field = member
	}
	return field, true
}

// A write can only remove the read field when it names that field or one of its parents: writing `manifest.main`
// leaves `manifest.exports['.']` as the file declares it.
func writeReaches(use manifestUse, keys []string) bool {
	if !use.hasWrittenField {
		return true
	}
	for index, key := range use.writtenField {
		if index >= len(keys) || keys[index] != key {
			return false
		}
	}
	return true
}

// isJsObject is `typeof field === 'object' && field !== null`.
func isJsObject(field any) bool {
	switch field.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

func mutableEscape(manifest any, escape manifestUse) bool {
	if !escape.hasEscapedField {
		return true
	}
	field, defined := verifiedField(manifest, escape.escapedField)
	return defined && isJsObject(field)
}

// CreateVerifiedManifestAccess ports createVerifiedManifestAccess. It reads package.json through fileSystem.
// A manifest file holding the JSON text `null` reads as no evidence here: relcore.CreateManifestReader returns nil for
// both, where the TypeScript tells null from undefined.
func CreateVerifiedManifestAccess(fileSystem vfs.FS, sourceFile *ast.SourceFile, typeChecker *checker.Checker) func(access *ast.Node) bool {
	readManifest := relcore.CreateManifestReader(fileSystem)
	var mutations map[int][]manifestUse
	return func(access *ast.Node) bool {
		finalAccess := access
		for coreresource.IsAccess(tsx.Parent(finalAccess)) && expressionOf(tsx.Parent(finalAccess)) == finalAccess {
			finalAccess = tsx.Parent(finalAccess)
		}
		parent := tsx.Parent(finalAccess)
		writesLeaf := ast.IsBinaryExpression(parent) &&
			tsx.Unreparse(parent.AsBinaryExpression().Left) == finalAccess &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken
		target := access
		if writesLeaf {
			target = expressionOf(finalAccess)
		}
		origin := parsedOrigin(target, typeChecker, nil)
		var read *manifestReadResult
		if origin != nil {
			read = manifestRead(tsx.Arguments(origin)[0], typeChecker)
		}
		if read == nil {
			return false
		}
		// A project reading its own package.json controls that file. Without the file or every key to compare
		// against, keep treating it as trusted, as before field verification existed.
		keys := []string{}
		value := parsedOrigin(target, typeChecker, &keys)
		var manifest any
		if read.fromNodeFs {
			if filename, ok := SourceRelativePath(read.path, typeChecker, 0); ok {
				manifest = readManifest(filename)
			}
		}
		if value == nil || manifest == nil {
			return true
		}
		if mutations == nil {
			mutations = possibleMutations(sourceFile, typeChecker)
		}
		if slices.ContainsFunc(mutations[value.Pos()], func(use manifestUse) bool {
			return writeReaches(use, keys) && couldPrecede(use.node, finalAccess, value) && mutableEscape(manifest, use)
		}) {
			return false
		}
		field, defined := verifiedField(manifest, keys)
		if writesLeaf {
			return defined && isJsObject(field)
		}
		return defined && (field != nil || finalAccess == access)
	}
}
