// The router exports of a module, followed through constants and relative imports, and the breaking changes between two
// versions of them.
package contracts

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// maxRouterSteps bounds the walk: routers that name each other twice grow exponentially, and Node never finishes.
const maxRouterSteps = 500_000

type validatorField struct {
	value    *inputValidator
	optional bool
}

// inputValidator is Validator. A nil *inputValidator stands for undefined (unknown), and procedure.hasInput false for
// null.
type inputValidator struct {
	kind       string
	literal    string
	hasLiteral bool
	minimum    float64
	hasMinimum bool
	fields     *jskit.Map[string, validatorField]
}

type binding struct {
	module string
	name   string
}

// moduleScope is Scope.
type moduleScope struct {
	name   string
	file   *ast.SourceFile
	values map[string]*ast.Node
	// exported maps an export to its local name; an empty local name is null.
	exported        *jskit.Map[string, string]
	imports         *jskit.Map[string, binding]
	runtimeWildcard bool
}

func (s *moduleScope) malformed() bool {
	return len(s.file.Diagnostics()) > 0
}

// exportedValue is the expression an export names in this module.
func (s *moduleScope) exportedValue(name string) *ast.Node {
	local, _ := s.exported.Get(name)
	if local == "" {
		return nil
	}
	return s.values[local]
}

type namedExpression struct {
	expression *ast.Node
	scope      *moduleScope
}

func collectExports(statement *ast.ExportDeclaration, scope *moduleScope) {
	if statement.IsTypeOnly {
		return
	}
	if statement.ExportClause == nil {
		scope.runtimeWildcard = scope.runtimeWildcard || statement.ModuleSpecifier != nil
		return
	}
	if statement.ExportClause.Kind != ast.KindNamedExports {
		return
	}
	for _, item := range statement.ExportClause.AsNamedExports().Elements.Nodes {
		specifier := item.AsExportSpecifier()
		if specifier.IsTypeOnly {
			continue
		}
		local := ""
		if statement.ModuleSpecifier == nil {
			local = item.Name().Text()
			if specifier.PropertyName != nil {
				local = specifier.PropertyName.Text()
			}
		}
		scope.exported.Set(item.Name().Text(), local)
	}
}

func collectConstants(statement *ast.Node, scope *moduleScope) {
	variables := statement.AsVariableStatement()
	list := variables.DeclarationList
	if list.Flags&ast.NodeFlagsConst == 0 {
		return
	}
	isExported := false
	if modifiers := statement.Modifiers(); modifiers != nil {
		isExported = slices.ContainsFunc(modifiers.Nodes, func(modifier *ast.Node) bool { return modifier.Kind == ast.KindExportKeyword })
	}
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		name, initializer := declaration.Name(), declaration.Initializer()
		if name.Kind != ast.KindIdentifier || initializer == nil {
			continue
		}
		scope.values[name.Text()] = initializer
		if isExported {
			scope.exported.Set(name.Text(), name.Text())
		}
	}
}

func collectNamedImports(statement *ast.ImportDeclaration, scope *moduleScope) {
	if statement.ModuleSpecifier == nil || statement.ModuleSpecifier.Kind != ast.KindStringLiteral || statement.ImportClause == nil ||
		statement.ImportClause.AsImportClause().PhaseModifier == ast.KindTypeKeyword {
		return
	}
	for _, item := range namedImports(statement) {
		specifier := item.AsImportSpecifier()
		if specifier.IsTypeOnly {
			continue
		}
		name := item.Name().Text()
		if specifier.PropertyName != nil {
			name = specifier.PropertyName.Text()
		}
		scope.imports.Set(item.Name().Text(), binding{module: statement.ModuleSpecifier.Text(), name: name})
	}
}

// parseScope panics with a contractError for a text too deeply nested to parse.
func parseScope(name string, text string) *moduleScope {
	scope := &moduleScope{
		name: name, file: parseTypeScript(name, text), values: map[string]*ast.Node{},
		exported: jskit.NewMap[string, string](), imports: jskit.NewMap[string, binding](),
	}
	for _, statement := range scope.file.Statements.Nodes {
		switch statement.Kind {
		case ast.KindVariableStatement:
			collectConstants(statement, scope)
		case ast.KindExportDeclaration:
			collectExports(statement.AsExportDeclaration(), scope)
		case ast.KindImportDeclaration:
			collectNamedImports(statement.AsImportDeclaration(), scope)
		}
	}
	return scope
}

type methodCall struct {
	name      string
	receiver  *ast.Node
	arguments []*ast.Node
}

func methodOf(expression *ast.Node) (methodCall, bool) {
	if expression == nil || expression.Kind != ast.KindCallExpression || expression.Expression().Kind != ast.KindPropertyAccessExpression {
		return methodCall{}, false
	}
	access := expression.Expression()
	return methodCall{name: access.Name().Text(), receiver: access.Expression(), arguments: tsx.Arguments(expression)}, true
}

func importedFrom(scope *moduleScope, expression *ast.Node, module string, name string) bool {
	if expression.Kind != ast.KindIdentifier {
		return false
	}
	bound, ok := scope.imports.Get(expression.Text())
	return ok && bound.module == module && bound.name == name
}

// lookup is sourceModules: what a name of a module stands for, on one side of the comparison.
type lookup struct {
	side    string
	read    moduleReader
	modules map[string]*moduleScope
	// incomplete and malformed gather why a module could not be followed; malformed may be nil.
	incomplete *jskit.Set[string]
	malformed  *jskit.Set[string]
	steps      *int
}

func newLookup(side string, read moduleReader, incomplete *jskit.Set[string], malformed *jskit.Set[string]) *lookup {
	return &lookup{side: side, read: read, modules: map[string]*moduleScope{}, incomplete: incomplete, malformed: malformed, steps: new(int)}
}

func (l *lookup) spend() {
	*l.steps++
	if *l.steps > maxRouterSteps {
		panic(contractError{message: "Maximum call stack size exceeded"})
	}
}

func (l *lookup) find(scope *moduleScope, identifier string) (namedExpression, bool) {
	l.spend()
	if expression := scope.values[identifier]; expression != nil {
		return namedExpression{scope: scope, expression: expression}, true
	}
	bound, ok := scope.imports.Get(identifier)
	if !ok || !strings.HasPrefix(bound.module, ".") {
		return namedExpression{}, false
	}
	module, ok := l.read(l.side, scope.name, bound.module)
	if !ok {
		l.incomplete.Add("tRPC module " + bound.module + " from " + scope.name + " is unavailable.")
		return namedExpression{}, false
	}
	imported := l.modules[module.file]
	if imported == nil {
		imported = parseScope(module.file, module.text)
		l.modules[module.file] = imported
	}
	if imported.malformed() {
		reason := "tRPC module " + module.file + " has invalid syntax."
		l.incomplete.Add(reason)
		if l.malformed != nil && hasTrpcInitializer(imported) {
			l.malformed.Add(reason)
		}
		return namedExpression{}, false
	}
	if exported := imported.exportedValue(bound.name); exported != nil {
		return namedExpression{scope: imported, expression: exported}, true
	}
	return namedExpression{}, false
}

type finder func(scope *moduleScope, identifier string) (namedExpression, bool)

func resolveName(value namedExpression, find finder) (namedExpression, bool) {
	var seen map[string]bool
	for value.expression.Kind == ast.KindIdentifier {
		name := value.expression.Text()
		key := value.scope.name + "\x00" + name
		if seen[key] {
			return namedExpression{}, false
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		seen[key] = true
		next, ok := find(value.scope, name)
		if !ok {
			return namedExpression{}, false
		}
		value = next
	}
	return value, true
}

func (l *lookup) initialized(value namedExpression) bool {
	resolved, ok := resolveName(value, l.find)
	if !ok {
		return false
	}
	call, ok := methodOf(resolved.expression)
	if !ok || call.name != "create" {
		return false
	}
	initializer := call.receiver
	if chain, ok := methodOf(call.receiver); ok && chain.name == "context" {
		initializer = chain.receiver
	}
	return importedFrom(resolved.scope, initializer, "@trpc/server", "initTRPC")
}

// factory is the member of an initTRPC instance the value names; empty for none.
func (l *lookup) factory(value namedExpression) string {
	l.spend()
	resolved, ok := resolveName(value, l.find)
	if !ok || resolved.expression.Kind != ast.KindPropertyAccessExpression {
		return ""
	}
	if l.initialized(namedExpression{scope: resolved.scope, expression: resolved.expression.Expression()}) {
		return resolved.expression.Name().Text()
	}
	return ""
}

func (l *lookup) objectValidator(scope *moduleScope, expression *ast.Node, depth int) *inputValidator {
	if expression.Kind != ast.KindObjectLiteralExpression {
		return nil
	}
	fields := jskit.NewMap[string, validatorField]()
	for _, property := range expression.AsObjectLiteralExpression().Properties.Nodes {
		if property.Kind != ast.KindPropertyAssignment {
			return nil
		}
		name := property.Name()
		if (name.Kind != ast.KindIdentifier && name.Kind != ast.KindStringLiteral) || fields.Has(name.Text()) {
			return nil
		}
		initializer := property.AsPropertyAssignment().Initializer
		call, isMethod := methodOf(initializer)
		optional := isMethod && call.name == "optional" && len(call.arguments) == 0
		if optional {
			initializer = call.receiver
		}
		value := l.validator(scope, initializer, depth+1)
		if value == nil {
			return nil
		}
		fields.Set(name.Text(), validatorField{value: value, optional: optional})
	}
	return &inputValidator{kind: "object", fields: fields}
}

func literalValidator(scope *moduleScope, literal *ast.Node) *inputValidator {
	switch literal.Kind {
	case ast.KindStringLiteral:
		return &inputValidator{kind: "string", literal: literal.Text(), hasLiteral: true}
	case ast.KindNumericLiteral:
		return &inputValidator{kind: "number", literal: literal.Text(), hasLiteral: true}
	case ast.KindTrueKeyword, ast.KindFalseKeyword:
		return &inputValidator{kind: "boolean", literal: textOf(scope.file, literal), hasLiteral: true}
	}
	return nil
}

func (l *lookup) validator(scope *moduleScope, expression *ast.Node, depth int) *inputValidator {
	checkNesting(depth)
	l.spend()
	call, ok := methodOf(expression)
	if !ok {
		return nil
	}
	if importedFrom(scope, call.receiver, "zod", "z") {
		switch {
		case (call.name == "string" || call.name == "number" || call.name == "boolean") && len(call.arguments) == 0:
			return &inputValidator{kind: call.name}
		case call.name == "object" && len(call.arguments) == 1:
			return l.objectValidator(scope, call.arguments[0], depth)
		case call.name == "literal" && len(call.arguments) == 1:
			if literal := literalValidator(scope, call.arguments[0]); literal != nil {
				return literal
			}
		}
	}
	if call.name != "min" || len(call.arguments) != 1 || call.arguments[0].Kind != ast.KindNumericLiteral {
		return nil
	}
	number, ok := jskit.ToNumber(call.arguments[0].Text())
	if !ok {
		return nil
	}
	base := l.validator(scope, call.receiver, depth+1)
	minimum := math.Ceil(number)
	if base == nil || base.kind != "string" || base.hasLiteral || math.Abs(minimum) > 1<<53-1 || math.IsNaN(minimum) {
		return nil
	}
	narrowed := *base
	narrowed.minimum, narrowed.hasMinimum = math.Max(base.minimum, minimum), true
	return &narrowed
}

type procedure struct {
	node  *ast.Node
	scope *moduleScope
	kind  string
	// input is nil for unknown; hasInput false is a procedure without .input().
	input    *inputValidator
	hasInput bool
}

type routerInventory struct {
	procedures *jskit.Map[string, procedure]
	unknown    []string
}

func (l *lookup) procedure(value namedExpression) (procedure, bool) {
	end, ok := methodOf(value.expression)
	if !ok || (end.name != "query" && end.name != "mutation" && end.name != "subscription") {
		return procedure{}, false
	}
	found := procedure{node: value.expression, scope: value.scope, kind: end.name}
	input, isMethod := methodOf(end.receiver)
	if isMethod && input.name == "input" && l.factory(namedExpression{scope: value.scope, expression: input.receiver}) == "procedure" {
		found.hasInput = true
		if len(input.arguments) == 1 {
			found.input = l.validator(value.scope, input.arguments[0], 0)
		}
		return found, true
	}
	if l.factory(namedExpression{scope: value.scope, expression: end.receiver}) == "procedure" {
		return found, true
	}
	return procedure{}, false
}

type routerWalk struct {
	lookup *lookup
	found  routerInventory
	active map[*ast.Node]bool
}

func (w *routerWalk) unknown(prefix string) {
	w.lookup.spend()
	w.found.unknown = append(w.found.unknown, prefix)
}

func (w *routerWalk) members(resolved namedExpression, arguments []*ast.Node, prefix string, depth int) {
	if len(arguments) != 1 || arguments[0].Kind != ast.KindObjectLiteralExpression {
		w.unknown(prefix)
		return
	}
	for _, member := range arguments[0].AsObjectLiteralExpression().Properties.Nodes {
		w.lookup.spend()
		if member.Kind != ast.KindPropertyAssignment && member.Kind != ast.KindShorthandPropertyAssignment {
			w.unknown(prefix)
			continue
		}
		key := member.Name()
		if key.Kind != ast.KindIdentifier && key.Kind != ast.KindStringLiteral {
			w.unknown(prefix)
			continue
		}
		name := key.Text()
		if prefix != "" {
			name = prefix + "." + name
		}
		child := key
		if member.Kind == ast.KindPropertyAssignment {
			child = member.AsPropertyAssignment().Initializer
		}
		if !w.walk(namedExpression{scope: resolved.scope, expression: child}, name, depth+1) {
			w.unknown(name)
		}
	}
}

func (w *routerWalk) walk(value namedExpression, prefix string, depth int) bool {
	checkNesting(depth)
	w.lookup.spend()
	resolved, ok := resolveName(value, w.lookup.find)
	if !ok || w.active[resolved.expression] {
		return false
	}
	expression := resolved.expression
	maker := ""
	if expression.Kind == ast.KindCallExpression {
		maker = w.lookup.factory(namedExpression{scope: resolved.scope, expression: expression.Expression()})
	}
	if maker == "router" || maker == "mergeRouters" {
		w.active[expression] = true
		if maker == "mergeRouters" {
			w.merged(resolved, prefix, depth)
		} else {
			w.members(resolved, tsx.Arguments(expression), prefix, depth)
		}
		delete(w.active, expression)
		return true
	}
	if prefix == "" {
		return false
	}
	leaf, ok := w.lookup.procedure(resolved)
	if !ok {
		return false
	}
	if w.found.procedures.Has(prefix) {
		w.unknown(prefix)
	}
	w.found.procedures.Set(prefix, leaf)
	return true
}

// merged walks every router that a mergeRouters call combines.
func (w *routerWalk) merged(resolved namedExpression, prefix string, depth int) {
	for _, argument := range tsx.Arguments(resolved.expression) {
		if !w.walk(namedExpression{scope: resolved.scope, expression: argument}, prefix, depth+1) {
			w.unknown(prefix)
		}
	}
}

// inventory is nil where root is not a router.
func (l *lookup) inventory(root namedExpression) *routerInventory {
	walk := &routerWalk{lookup: l, found: routerInventory{procedures: jskit.NewMap[string, procedure]()}, active: map[*ast.Node]bool{}}
	if walk.walk(root, "", 0) {
		return &walk.found
	}
	return nil
}

// narrows reports whether the replacement rejects something the previous validator accepted.
func narrows(previous, replacement *inputValidator) bool {
	if previous.kind != replacement.kind {
		return true
	}
	if previous.fields != nil && replacement.fields != nil {
		for _, name := range replacement.fields.Keys() {
			field, _ := replacement.fields.Get(name)
			existing, existed := previous.fields.Get(name)
			if !field.optional && (!existed || existing.optional) {
				return true
			}
			if existed && narrows(existing.value, field.value) {
				return true
			}
		}
	}
	if replacement.hasLiteral {
		return !previous.hasLiteral || previous.literal != replacement.literal
	}
	if previous.hasLiteral {
		return float64(tsx.UTF16Len(previous.literal)) < replacement.minimum
	}
	return replacement.minimum > previous.minimum
}

func hasTrpcInitializer(scope *moduleScope) bool {
	for _, name := range scope.imports.Keys() {
		if bound, _ := scope.imports.Get(name); bound.module == "@trpc/server" && bound.name == "initTRPC" {
			return true
		}
	}
	return false
}

func hasTrpcInitializerImport(text string, name string) bool {
	return strings.Contains(text, "import") && hasTrpcInitializer(parseScope(name, text))
}

// hasRouterEvidence: the parser can keep a valid router declaration before a later syntax error.
func hasRouterEvidence(scope *moduleScope, l *lookup) bool {
	if hasTrpcInitializer(scope) {
		return true
	}
	for _, name := range scope.exported.Keys() {
		if expression := scope.exportedValue(name); expression != nil && l.inventory(namedExpression{scope: scope, expression: expression}) != nil {
			return true
		}
	}
	return false
}

func writeValidator(signature *strings.Builder, input *inputValidator) {
	if len(signature.String()) > maxSourceBytes {
		panic(contractError{message: "Maximum call stack size exceeded"})
	}
	signature.WriteString(strconv.Quote(input.kind))
	if input.hasLiteral {
		signature.WriteString(" literal " + strconv.Quote(input.literal))
	}
	if input.hasMinimum {
		signature.WriteString(" minimum " + jskit.NumberToString(input.minimum))
	}
	if input.fields == nil {
		return
	}
	names := input.fields.Keys()
	slices.SortFunc(names, jskit.CompareStrings)
	signature.WriteString("{")
	for _, name := range names {
		field, _ := input.fields.Get(name)
		signature.WriteString(strconv.Quote(name) + ":" + strconv.FormatBool(field.optional) + " ")
		writeValidator(signature, field.value)
		signature.WriteString(",")
	}
	signature.WriteString("}")
}

// routerSignature is equal for routers with the same procedures; empty where part of the router is unknown.
func routerSignature(router *routerInventory) string {
	if router == nil || router.procedures.Len() == 0 || len(router.unknown) > 0 {
		return ""
	}
	routes := router.procedures.Keys()
	slices.SortFunc(routes, jskit.CompareStrings)
	var signature strings.Builder
	for _, route := range routes {
		found, _ := router.procedures.Get(route)
		signature.WriteString(strconv.Quote(route) + " " + found.kind + " ")
		switch {
		case !found.hasInput:
			signature.WriteString("null")
		case found.input == nil:
			return ""
		default:
			writeValidator(&signature, found.input)
		}
		signature.WriteString(";")
	}
	return signature.String()
}

// trpcExportNames is nil where the module's exports cannot be told.
func trpcExportNames(text string, name string) *jskit.Map[string, string] {
	scope := parseScope(name, text)
	if scope.malformed() || scope.runtimeWildcard {
		return nil
	}
	return scope.exported
}

func traceBaselineTrpcModules(text string, name string, read moduleReader) {
	scope := parseScope(name, text)
	l := newLookup("old", read, jskit.NewSet[string](), nil)
	for _, exported := range scope.exported.Keys() {
		if expression := scope.exportedValue(exported); expression != nil {
			l.inventory(namedExpression{scope: scope, expression: expression})
		}
	}
}

func hasLocalRouterCall(scope *moduleScope, expression *ast.Node) bool {
	local := func(local *moduleScope, name string) (namedExpression, bool) {
		value := local.values[name]
		return namedExpression{scope: local, expression: value}, value != nil
	}
	root, ok := resolveName(namedExpression{scope: scope, expression: expression}, local)
	if !ok || root.expression.Kind != ast.KindCallExpression {
		return false
	}
	callee := root.expression.Expression()
	if resolved, ok := resolveName(namedExpression{scope: scope, expression: callee}, local); ok {
		callee = resolved.expression
	}
	name := ""
	switch callee.Kind {
	case ast.KindPropertyAccessExpression:
		name = callee.Name().Text()
	case ast.KindIdentifier:
		bound, _ := scope.imports.Get(callee.Text())
		name = bound.name
	}
	return name == "router" || name == "mergeRouters"
}

type routerExportSignature struct {
	name      string
	signature string
}

// trpcRouterSignatures are the signatures of the routers a module exports, in export order.
func trpcRouterSignatures(text string, file string, side string, read moduleReader) []routerExportSignature {
	scope := parseScope(file, text)
	if scope.malformed() || scope.runtimeWildcard {
		return nil
	}
	unavailable := jskit.NewSet[string]()
	l := newLookup(side, read, unavailable, nil)
	var signatures []routerExportSignature
	for _, name := range scope.exported.Keys() {
		expression := scope.exportedValue(name)
		if expression == nil {
			continue
		}
		clearSet(unavailable)
		signature := routerSignature(l.inventory(namedExpression{scope: scope, expression: expression}))
		if signature != "" && unavailable.Len() == 0 {
			signatures = append(signatures, routerExportSignature{name: name, signature: signature})
		}
	}
	return signatures
}

func clearSet(set *jskit.Set[string]) {
	for _, value := range slices.Clone(set.Values()) {
		set.Delete(value)
	}
}

type renamedExport struct {
	name       string
	expression *ast.Node
}

// renamedRouter pairs the only removed export with the only added one.
func renamedRouter(before, after *moduleScope) *renamedExport {
	if before.runtimeWildcard || after.runtimeWildcard {
		return nil
	}
	missingFrom := func(source, other *moduleScope) []string {
		return slices.DeleteFunc(slices.Clone(source.exported.Keys()), other.exported.Has)
	}
	removed, added := missingFrom(before, after), missingFrom(after, before)
	if len(removed) != 1 || len(added) != 1 {
		return nil
	}
	if expression := after.exportedValue(added[0]); expression != nil {
		return &renamedExport{name: removed[0], expression: expression}
	}
	return nil
}

type routerComparison struct {
	before, after             *moduleScope
	oldLookup, newLookup      *lookup
	unavailable, malformedSet *jskit.Set[string]
	rename                    *renamedExport
	movedExports              map[string]bool
	findings                  []*rule.Finding
	unknown                   []string
	incomplete                *jskit.Set[string]
}

func (c *routerComparison) addIncomplete(reasons *jskit.Set[string]) {
	for _, reason := range reasons.Values() {
		c.incomplete.Add(reason)
	}
}

type routerRoots struct {
	old, new *ast.Node
}

// comparisonPosition is the node's place in the compared file, or the fallback's where the node is imported.
func comparisonPosition(node *ast.Node, nodeScope *moduleScope, scope *moduleScope, fallback *ast.Node) position {
	if nodeScope == scope {
		return positionOf(nodeScope.file, node)
	}
	owner := ast.GetSourceFileOfNode(fallback)
	return positionOf(owner, fallback)
}

func (c *routerComparison) procedures(name string, previous, next *routerInventory, roots routerRoots) {
	paths := jskit.NewSet(previous.unknown...)
	if next != nil {
		for _, route := range next.unknown {
			paths.Add(route)
		}
	}
	for _, route := range paths.Values() {
		if route != "" {
			route = "." + route
		}
		c.unknown = append(c.unknown, name+route+" router composition is unknown.")
	}
	// covered reports whether an unknown part of the router contains the route.
	covered := func(route string) bool {
		if paths.Has("") || paths.Has(route) {
			return true
		}
		for index := 0; index < len(route); index++ {
			if route[index] == '.' && paths.Has(route[:index]) {
				return true
			}
		}
		return false
	}
	for _, route := range previous.procedures.Keys() {
		if covered(route) {
			continue
		}
		prior, _ := previous.procedures.Get(route)
		procedureName := name + "." + route
		if next != nil {
			if replacement, ok := next.procedures.Get(route); ok {
				c.change(procedureName, prior, replacement, roots)
				continue
			}
		}
		at := comparisonPosition(prior.node, prior.scope, c.before, roots.old)
		c.findings = append(c.findings, locatedFinding(at, "api-removed-operation", "old", "tRPC procedure "+procedureName+" was removed."))
	}
}

func (c *routerComparison) change(name string, previous, replacement procedure, roots routerRoots) {
	report := func(ruleID string, message string) {
		fallback := roots.new
		if fallback == nil {
			fallback = roots.old
		}
		at := comparisonPosition(replacement.node, replacement.scope, c.after, fallback)
		c.findings = append(c.findings, locatedFinding(at, ruleID, "new", message))
	}
	switch {
	case previous.kind != replacement.kind:
		report("api-type-changed", "tRPC procedure "+name+" changed from "+previous.kind+" to "+replacement.kind+".")
	case (previous.hasInput && previous.input == nil) || (replacement.hasInput && replacement.input == nil):
		c.unknown = append(c.unknown, name+" input validator is unknown.")
	case replacement.hasInput && (!previous.hasInput || narrows(previous.input, replacement.input)):
		ruleID := "api-required-input"
		if previous.hasInput {
			ruleID = "api-type-changed"
		}
		report(ruleID, "tRPC procedure "+name+" accepts a narrower input.")
	}
}

func (c *routerComparison) missingModules(previous, next *routerInventory, roots routerRoots) {
	switch {
	case previous != nil || next != nil:
		c.addIncomplete(c.unavailable)
	case c.malformedSet.Len() > 0 &&
		(hasLocalRouterCall(c.before, roots.old) || (roots.new != nil && hasLocalRouterCall(c.after, roots.new))):
		c.addIncomplete(c.malformedSet)
	}
}

func (c *routerComparison) skipRenamed(name string, previous *routerInventory, expression *ast.Node) bool {
	previousSignature := routerSignature(previous)
	clearSet(c.unavailable)
	replacement := c.newLookup.inventory(namedExpression{scope: c.after, expression: expression})
	c.addIncomplete(c.unavailable)
	if replacement == nil || len(replacement.unknown) > 0 || c.unavailable.Len() > 0 {
		c.unknown = append(c.unknown, name+" router composition is unknown after export rename.")
		return true
	}
	return previousSignature != "" && previousSignature == routerSignature(replacement)
}

func (c *routerComparison) export(name string, oldRoot *ast.Node) {
	clearSet(c.unavailable)
	clearSet(c.malformedSet)
	previous := c.oldLookup.inventory(namedExpression{scope: c.before, expression: oldRoot})
	if previous == nil && c.unavailable.Len() == 0 {
		return
	}
	roots := routerRoots{old: oldRoot, new: c.after.exportedValue(name)}
	var next *routerInventory
	if roots.new != nil {
		next = c.newLookup.inventory(namedExpression{scope: c.after, expression: roots.new})
	}
	c.missingModules(previous, next, roots)
	if previous == nil {
		return
	}
	if next == nil {
		if c.after.exported.Has(name) || c.after.runtimeWildcard {
			c.unknown = append(c.unknown, name+" router composition is unknown.")
			return
		}
		if c.movedExports[name] {
			return
		}
		if c.rename != nil && c.rename.name == name && c.skipRenamed(name, previous, c.rename.expression) {
			return
		}
	}
	c.procedures(name, previous, next, roots)
}

type trpcResult struct {
	findings   []*rule.Finding
	unknown    []string
	incomplete []string
}

func compareTrpc(oldText, newText, file string, read moduleReader, movedExports map[string]bool) trpcResult {
	before := parseScope(file, oldText)
	after := parseScope(file, newText)
	unavailable, malformed := jskit.NewSet[string](), jskit.NewSet[string]()
	oldLookup := newLookup("old", read, unavailable, malformed)
	newSide := newLookup("new", read, unavailable, malformed)
	newSide.steps = oldLookup.steps
	if before.malformed() || after.malformed() {
		if hasRouterEvidence(before, oldLookup) || hasRouterEvidence(after, newSide) {
			return trpcResult{incomplete: []string{"tRPC router source has invalid syntax."}}
		}
		return trpcResult{}
	}
	comparison := &routerComparison{
		before: before, after: after, oldLookup: oldLookup, newLookup: newSide,
		unavailable: unavailable, malformedSet: malformed, rename: renamedRouter(before, after),
		movedExports: movedExports, incomplete: jskit.NewSet[string](),
	}
	for _, name := range before.exported.Keys() {
		if oldRoot := before.exportedValue(name); oldRoot != nil {
			comparison.export(name, oldRoot)
		}
	}
	return trpcResult{findings: comparison.findings, unknown: comparison.unknown, incomplete: comparison.incomplete.Values()}
}
