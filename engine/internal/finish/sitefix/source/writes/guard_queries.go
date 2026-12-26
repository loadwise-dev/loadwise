package writes

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	cacheTTLSeconds  = 30
	maxCachedLookups = "10_000"
)

var (
	guardQueryWrappedFix = fixkit.RequireReview(
		"Adds a cache with a chosen TTL, so changed rows show up late.",
		guardQueryFix,
		nil,
	)
	typedExtRe         = jsre.MustCompile(`\.[cm]?tsx?$`, "i")
	accessStateWordsRe = jsre.MustCompile(`revok|role|permission|tokenVersion|banned|blocked|suspend|disabled|isActive|deactivat`, "i")
	wordOnlyRe         = jsre.MustCompile(`^\w+$`, "")
)

type lookupNames struct {
	cache  string
	ttl    string
	limit  string
	loader string
}

func isLiteralNode(node *ast.Node) bool {
	if ast.IsStringLiteralLike(node) || ast.IsNumericLiteral(node) {
		return true
	}
	switch node.Kind {
	case ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword:
		return true
	}
	return false
}

func isKeyPart(node *ast.Node) bool {
	return fixkit.IsPlainReference(node) || isLiteralNode(node)
}

func variableParts(values []*ast.Node) []*ast.Node {
	var parts []*ast.Node
	for _, v := range values {
		if !isKeyPart(v) {
			return nil
		}
		if !isLiteralNode(v) {
			parts = append(parts, v)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return parts
}

func isConstantExpr(node *ast.Node) bool {
	constant := true
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if !constant {
			return
		}
		if ast.IsIdentifier(child) {
			parent := tsx.Parent(child)
			isName := parent != nil &&
				((ast.IsPropertyAssignment(parent) && parent.Name() == child) ||
					(ast.IsPropertyAccessExpression(parent) && parent.Name() == child))
			if !isName && child.Text() != "undefined" {
				constant = false
			}
			return
		}
		if child.Kind == ast.KindThisKeyword || ast.IsCallExpression(child) {
			constant = false
			return
		}
		tsx.ForEachChild(child, visit)
	}
	visit(node)
	return constant
}

func keyPartsOfWhere(where *ast.Node) []*ast.Node {
	if !ast.IsObjectLiteralExpression(where) {
		return nil
	}
	props := where.AsObjectLiteralExpression().Properties.Nodes
	if len(props) == 0 {
		return nil
	}
	values := make([]*ast.Node, 0, len(props))
	for _, prop := range props {
		if ast.IsShorthandPropertyAssignment(prop) {
			values = append(values, prop.Name())
		} else if ast.IsPropertyAssignment(prop) {
			values = append(values, ast.SkipOuterExpressions(prop.Initializer(), ast.OEKAll))
		} else {
			return nil
		}
	}
	return variableParts(values)
}

func lookupKey(source *ast.SourceFile, call *ast.Node, access *ast.Node) []*ast.Node {
	method := access.Name().Text()
	args := call.Arguments()
	if len(args) == 0 {
		return nil
	}
	first := args[0]
	rest := args[1:]
	if method == "query" {
		if !ast.IsStringLiteralLike(first) || len(rest) != 1 || !ast.IsArrayLiteralExpression(rest[0]) {
			return nil
		}
		return variableParts(rest[0].AsArrayLiteralExpression().Elements.Nodes)
	}
	options := ast.SkipOuterExpressions(first, ast.OEKAll)
	if len(rest) > 0 || !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	if strings.HasSuffix(method, "By") {
		return keyPartsOfWhere(options)
	}
	props := options.AsObjectLiteralExpression().Properties.Nodes
	var whereProp *ast.Node
	for _, prop := range props {
		if ast.IsPropertyAssignment(prop) && fixkit.TextOf(source, prop.Name()) == "where" {
			whereProp = prop
			break
		}
	}
	if whereProp == nil {
		return nil
	}
	for _, prop := range props {
		if prop == whereProp {
			continue
		}
		if !ast.IsPropertyAssignment(prop) || !isConstantExpr(prop.Initializer()) {
			return nil
		}
	}
	return keyPartsOfWhere(ast.SkipOuterExpressions(whereProp.Initializer(), ast.OEKAll))
}

func receiverLabel(source *ast.SourceFile, access *ast.Node) string {
	receiver := access.Expression()
	var name string
	if ast.IsPropertyAccessExpression(receiver) {
		name = receiver.Name().Text()
	} else {
		name = fixkit.TextOf(source, receiver)
	}
	if wordOnlyRe.Test(name) {
		return name
	}
	return ""
}

func capitalized(name string) string {
	if name == "" {
		return ""
	}
	first := jskit.CharAt(name, 0)
	return jskit.ToUpperCase(first) + name[len(first):]
}

func fieldLines(names lookupNames, typed bool) []string {
	modifiers := ""
	mapExpr := "new Map()"
	if typed {
		modifiers = "private readonly "
		mapExpr = "new Map<string, { expiresAt: number; value: unknown }>()"
	}
	return []string{
		"// Guards run on every request, so this lookup is reused for a few seconds.",
		modifiers + names.cache + " = " + mapExpr + ";",
		modifiers + names.ttl + " = " + strconv.Itoa(cacheTTLSeconds) + "_000;",
		modifiers + names.limit + " = " + maxCachedLookups + ";",
		"",
	}
}

func helperLines(names lookupNames, typed bool) []string {
	signature := "async " + names.loader + "(key, load) {"
	cast := ""
	if typed {
		signature = "private async " + names.loader + "<T>(key: string, load: () => PromiseLike<T>): Promise<T> {"
		cast = " as T"
	}
	return []string{
		"",
		signature,
		"  const cached = this." + names.cache + ".get(key);",
		"  if (cached && cached.expiresAt > Date.now()) return cached.value" + cast + ";",
		"  const value = await load();",
		"  if (value === null || value === undefined) return value;",
		"  if (this." + names.cache + ".size >= this." + names.limit + ") this." + names.cache + ".clear();",
		"  this." + names.cache + ".set(key, { expiresAt: Date.now() + this." + names.ttl + ", value });",
		"  return value;",
		"}",
	}
}

func hasStaticModifier(method *ast.Node) bool {
	mods := method.Modifiers()
	if mods == nil {
		return false
	}
	for _, mod := range mods.Nodes {
		if mod.Kind == ast.KindStaticKeyword {
			return true
		}
	}
	return false
}

func instanceMethodClass(call *ast.Node) *ast.Node {
	child := call
	for parent := tsx.Parent(call); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsClassLike(parent) || ast.IsClassStaticBlockDeclaration(parent) || ast.IsPropertyDeclaration(parent) {
			return nil
		}
		if !ast.IsFunctionLike(parent) || ast.IsArrowFunction(parent) {
			continue
		}
		if !ast.IsMethodDeclaration(parent) || parent.Body() != child {
			return nil
		}
		classParent := tsx.Parent(parent)
		if classParent == nil || !ast.IsClassDeclaration(classParent) {
			return nil
		}
		if hasStaticModifier(parent) {
			return nil
		}
		return classParent
	}
	return nil
}

func guardQueryFix(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	call := fixkit.CalleeCall(node)
	if call == nil || !ast.IsPropertyAccessExpression(call.Expression()) {
		return nil
	}
	use := call
	for {
		parent := tsx.Parent(use)
		if parent == nil || !ast.IsOuterExpression(parent, ast.OEKAll) {
			break
		}
		use = parent
	}
	useParent := tsx.Parent(use)
	if useParent != nil && (ast.IsPropertyAccessExpression(useParent) || ast.IsElementAccessExpression(useParent)) {
		return nil
	}
	parts := lookupKey(source, call, call.Expression())
	label := receiverLabel(source, call.Expression())
	classNode := instanceMethodClass(call)
	if len(parts) == 0 || label == "" || classNode == nil || accessStateWordsRe.Test(fixkit.TextOf(source, classNode)) {
		return nil
	}
	cache, ok1 := fixkit.FreshName(source, label+"LookupCache", nil)
	ttl, ok2 := fixkit.FreshName(source, label+"LookupTtlMs", nil)
	limit, ok3 := fixkit.FreshName(source, label+"LookupMaxEntries", nil)
	loader, ok4 := fixkit.FreshName(source, "getOrLoad"+capitalized(label), nil)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return nil
	}
	names := lookupNames{cache: cache, ttl: ttl, limit: limit, loader: loader}
	typed := typedExtRe.Test(input.File.Absolute)
	var key string
	if len(parts) == 1 {
		key = "`${" + fixkit.TextOf(source, parts[0]) + "}`"
	} else {
		texts := make([]string, len(parts))
		for i, part := range parts {
			texts[i] = fixkit.TextOf(source, part)
		}
		key = "JSON.stringify([" + strings.Join(texts, ", ") + "].map(String))"
	}
	classIndent := fixkit.IndentationAt(text, fixkit.Start(source, classNode))
	members := classNode.AsClassDeclaration().Members
	memberIndent := classIndent + "  "
	if len(members.Nodes) > 0 {
		memberIndent = fixkit.IndentationAt(text, fixkit.Start(source, members.Nodes[0]))
	}
	openBrace := members.Pos() - 1
	if openBrace < 0 || openBrace >= len(text) || text[openBrace] != '{' {
		return nil
	}
	afterOpenLine := strings.IndexByte(text[openBrace:], '\n')
	if afterOpenLine < 0 {
		return nil
	}
	afterOpenLine += openBrace + 1
	closeLine := strings.LastIndexByte(text[:classNode.End()-1], '\n') + 1
	if jskit.Trim(text[openBrace+1:afterOpenLine]) != "" {
		return nil
	}
	if closeLine <= afterOpenLine || jskit.Trim(text[closeLine:classNode.End()]) != "}" {
		return nil
	}
	indentLines := func(lines []string) string {
		var b strings.Builder
		for _, line := range lines {
			if line != "" {
				b.WriteString(memberIndent)
				b.WriteString(line)
			}
			b.WriteByte('\n')
		}
		return b.String()
	}
	callStart := fixkit.Start(source, call)
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			{Start: afterOpenLine, End: afterOpenLine, NewText: indentLines(fieldLines(names, typed))},
			{Start: callStart, End: callStart, NewText: "this." + names.loader + "(" + key + ", () => "},
			{Start: call.End(), End: call.End(), NewText: ")"},
			{Start: closeLine, End: closeLine, NewText: indentLines(helperLines(names, typed))},
		},
		Note: "Caches this lookup for " + strconv.Itoa(cacheTTLSeconds) + " s per guard instance and per process, keyed by " + key + "; missing rows are not cached. A change to the row (status, role, token version, slug) shows up only after the TTL, so clear `this." + names.cache + "` where it changes, or lower `" + names.ttl + "`, if that delay is not acceptable. Requests share the cached object, so do not mutate it.",
	}
}
