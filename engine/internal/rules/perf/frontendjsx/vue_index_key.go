package frontendjsx

// vue-index-as-key: `<li v-for="(row, index) in rows" :key="index"><input v-model="row.name"></li>`. An index key
// ties each rendered row to its position, so Vue patches rows in place when items are inserted, removed or reordered,
// and form input, bound values and transitions stay with the position. Reported only when the row holds such state.

import (
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// TODO(H-model): MarkupElement and MarkupDocument are hoisted into model by H-model, and the template package aliases
// them from there; until model declares them this file names them through the template package, which is the same
// type afterwards.

// Attribute is Attribute; Value is nil when the attribute has no value.
type Attribute struct {
	Name  string
	Value *string
	Start int
	End   int
}

// VueLoopScopes is VueLoopScopes (a WeakMap keyed by element; only looked up, never iterated).
type VueLoopScopes map[*template.MarkupElement][]*jskit.Set[string]

// ReadAttributes is ReadAttributes.
type ReadAttributes func(element *template.MarkupElement) []Attribute

// LineColumn is the { line, column } object of Position.
type LineColumn struct {
	Line   int
	Column int
}

// Position is Position.
type Position func(element *template.MarkupElement, attribute Attribute) LineColumn

// loopAliases is the TS type LoopAliases.
type loopAliases struct {
	item  string
	index string
}

var vueIndexKeyLoop = jsre.MustCompile(`^\s*\(([\s\S]*)\)\s+(?:in|of)\s+(\S[\s\S]*)$`, "")

var vueIndexKeyIdentifier = jsre.MustCompile(`^[$A-Z_a-z][$\w]*$`, "")

// With two aliases the second is the index over an array but the property key over an object, which is stable. Only a
// name that says it is an index is read as one; the third alias (`(value, key, index) in object`) always is.
var indexName = jsre.MustCompile(`^(?:i|j|idx|index|[$\w]*(?:Index|Idx))$`, "")
var keyBindings = jskit.NewSet(":key", "v-bind:key")

// `v-model`, `v-model:title` or `v-model.trim`: a two-way binding on an element or a component.
var modelBinding = jsre.MustCompile(`^v-model(?:[:.]|$)`, "")

// Built-in elements that keep per-row transition or cached component state.
var statefulBuiltIns = jskit.NewSet("transition", "Transition", "keep-alive", "KeepAlive")
var transitionGroups = jskit.NewSet("transition-group", "TransitionGroup")

var whitespaceCharacters = jsre.MustCompile(`\s`, "g")

const vueIndexKeyRule = "vue-index-as-key"

// parseSnippet is `ts.createSourceFile(fileName, text, ts.ScriptTarget.Latest)`. typescript-go requires an absolute
// file name, so the snippet lives at the root; its name is never read.
func parseSnippet(fileName string, text string, scriptKind core.ScriptKind) *ast.SourceFile {
	rootedName := "/" + fileName
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: rootedName, Path: tspath.Path(rootedName)}, text, scriptKind)
}

// isSafeInteger is `Number.isSafeInteger(Number(text))`.
func isSafeInteger(text string) bool {
	number, ok := jskit.ToNumber(text)
	return ok && number == math.Trunc(number) && math.Abs(number) <= 9007199254740991
}

func ReadVueNumericConstants(file string, text string) *jskit.Set[string] {
	numeric := jskit.NewSet[string]()
	if !strings.Contains(text, "v-for") || !strings.Contains(text, "setup") || !strings.Contains(text, "<script") {
		return numeric
	}
	// A nil entry is the TS undefined.
	setupScripts := []*string{}
	template.TemplateDocument(file, text, template.DialectVue, &template.TemplateDocumentOptions{
		Observers: &template.TemplateObservers{
			Script: func(source string, attributes []*template.MarkupAttribute, start int, end int) {
				hasSetup := false
				var language *template.MarkupAttributeValue
				external := false
				for _, attribute := range attributes {
					if attribute.Name == "setup" && attribute.Value.Kind == template.MarkupValueStatic {
						hasSetup = true
					}
					if language == nil && attribute.Name == "lang" {
						language = &attribute.Value
					}
					if attribute.Name == "src" {
						external = true
					}
				}
				if !hasSetup {
					return
				}
				supported := language == nil ||
					(language.Kind == template.MarkupValueStatic && (language.Text == "js" || language.Text == "ts"))
				if external || !supported {
					setupScripts = append(setupScripts, nil)
					return
				}
				setupScripts = append(setupScripts, &source)
			},
		},
	})
	if len(setupScripts) != 1 || setupScripts[0] == nil || *setupScripts[0] == "" {
		return numeric
	}
	script := parseSnippet("setup.ts", *setupScripts[0], core.ScriptKindTS)
	if len(script.Diagnostics()) > 0 {
		return numeric
	}
	for _, statement := range script.Statements.Nodes {
		if !ast.IsVariableStatement(statement) ||
			!coresyntaxast.HasBitFlag(statement.AsVariableStatement().DeclarationList.Flags, ast.NodeFlagsConst) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			name, initializer := declaration.Name(), declaration.Initializer()
			if !ast.IsIdentifier(name) || initializer == nil {
				continue
			}
			value := callsyntax.SkipOuterExpressions(initializer)
			if ast.IsNumericLiteral(value) && isSafeInteger(value.Text()) {
				numeric.Add(name.Text())
			}
		}
	}
	return numeric
}

func isObjectLiteralSource(source string) bool {
	if !strings.HasPrefix(source, "{") && !strings.HasPrefix(source, "(") {
		return false
	}
	parsed := parseSnippet("v-for.js", "("+source+")", core.ScriptKindJS)
	if len(parsed.Diagnostics()) > 0 || len(parsed.Statements.Nodes) == 0 {
		return false
	}
	statement := parsed.Statements.Nodes[0]
	return ast.IsExpressionStatement(statement) &&
		ast.IsObjectLiteralExpression(callsyntax.SkipOuterExpressions(statement.Expression()))
}

// loopAliasesOf is loopAliases of the TS; nil is the TS undefined. hasAncestors is false where the TS ancestors are
// undefined.
func loopAliasesOf(loop *string, numeric *jskit.Set[string], ancestors []*jskit.Set[string], hasAncestors bool) *loopAliases {
	if loop == nil {
		return nil
	}
	match := vueIndexKeyLoop.Exec(*loop)
	if match == nil {
		return nil
	}
	aliasesText, _ := match.Group(1)
	loopSource, _ := match.Group(2)
	aliases := collections.SplitTopLevel(aliasesText, ",")
	if aliases == nil || collections.IsFixedList(loopSource) || collections.IsUnusedAlias(aliases[0]) {
		return nil
	}
	source := jskit.Trim(loopSource)
	if numeric.Has(source) && hasAncestors {
		shadowed := false
		for _, scope := range ancestors {
			if scope.Has(source) || scope.Has(template.UnknownVueBinding) {
				shadowed = true
				break
			}
		}
		if !shadowed {
			return nil
		}
	}
	if len(aliases) == 3 && vueIndexKeyIdentifier.Test(aliases[2]) {
		return &loopAliases{item: aliases[0], index: aliases[2]}
	}
	if len(aliases) == 2 && indexName.Test(aliases[1]) && !isObjectLiteralSource(source) {
		return &loopAliases{item: aliases[0], index: aliases[1]}
	}
	return nil
}

// A `v-model` on state indexed by the position, such as `v-model="open[index]"`, follows the index on purpose.
func bindsPositionState(value *string, aliases loopAliases) bool {
	if value == nil {
		return false
	}
	stripped := whitespaceCharacters.Replace(*value, func(match *jsre.Match) string { return "" })
	if !strings.Contains(stripped, "["+aliases.index+"]") {
		return false
	}
	parsed := parseSnippet("v-model.js", "("+*value+")", core.ScriptKindJS)
	if len(parsed.Diagnostics()) > 0 || len(parsed.Statements.Nodes) == 0 || !ast.IsExpressionStatement(parsed.Statements.Nodes[0]) {
		return false
	}
	receiver := callsyntax.SkipOuterExpressions(parsed.Statements.Nodes[0].Expression())
	indexed := false
	for ast.IsPropertyAccessExpression(receiver) || ast.IsElementAccessExpression(receiver) {
		if ast.IsElementAccessExpression(receiver) {
			key := callsyntax.SkipOuterExpressions(receiver.AsElementAccessExpression().ArgumentExpression)
			if ast.IsIdentifier(key) && key.Text() == aliases.index {
				indexed = true
			}
		}
		receiver = callsyntax.SkipOuterExpressions(receiver.Expression())
	}
	return indexed && !(ast.IsIdentifier(receiver) && receiver.Text() == aliases.item)
}

func vueIndexKeyHoldsRowState(element *template.MarkupElement, readAttributes ReadAttributes, aliases loopAliases) bool {
	if !element.VuePre && statefulBuiltIns.Has(element.TagName) {
		return true
	}
	models := []Attribute{}
	if !element.VuePre {
		for _, attribute := range readAttributes(element) {
			if modelBinding.Test(attribute.Name) {
				models = append(models, attribute)
			}
		}
	}
	if len(models) == 0 {
		if collections.IsFormControl(element.TagName) {
			return true
		}
	} else {
		for _, model := range models {
			if !bindsPositionState(model.Value, aliases) {
				return true
			}
		}
	}
	for _, child := range element.Children {
		if vueIndexKeyHoldsRowState(child, readAttributes, aliases) {
			return true
		}
	}
	return false
}

// indexKey is one value the TS generator indexKeys yields.
type indexKey struct {
	element *template.MarkupElement
	key     Attribute
	index   string
	source  string
}

// indexKeySearch is what the walk of one template reads and collects.
type indexKeySearch struct {
	readAttributes ReadAttributes
	numeric        *jskit.Set[string]
	scopes         VueLoopScopes
	found          []indexKey
}

func loopAndKeyAttributes(attributes []Attribute) (loops, keys []Attribute, keyIndex int) {
	keyIndex = -1
	for index, attribute := range attributes {
		if attribute.Name == "v-for" {
			loops = append(loops, attribute)
		}
		if keyBindings.Has(attribute.Name) {
			if len(keys) == 0 {
				keyIndex = index
			}
			keys = append(keys, attribute)
		}
	}
	if len(keys) != 1 {
		keyIndex = -1
	}
	return loops, keys, keyIndex
}

// An object bind or dynamic argument written after the key can replace it.
func mayOverrideKey(later []Attribute) bool {
	for _, attribute := range later {
		if attribute.Name == "v-bind" || strings.HasPrefix(attribute.Name, ":[") || strings.HasPrefix(attribute.Name, "v-bind:[") {
			return true
		}
	}
	return false
}

// indexKeys is the generator of the TS; the yielded values are appended to search.found in the order it yields them.
func indexKeys(elements []*template.MarkupElement, inTransitionGroup bool, search *indexKeySearch) {
	for _, element := range elements {
		if element.VuePre {
			continue
		}
		attributes := search.readAttributes(element)
		loops, keys, keyIndex := loopAndKeyAttributes(attributes)
		hasLaterKeyOverride := keyIndex >= 0 && mayOverrideKey(attributes[keyIndex+1:])
		var aliases *loopAliases
		if len(loops) == 1 && len(keys) == 1 && !hasLaterKeyOverride {
			ancestors, hasAncestors := search.scopes[element]
			aliases = loopAliasesOf(loops[0].Value, search.numeric, ancestors, hasAncestors)
		}
		if aliases != nil &&
			keys[0].Value != nil && jskit.Trim(*keys[0].Value) == aliases.index &&
			(inTransitionGroup || vueIndexKeyHoldsRowState(element, search.readAttributes, *aliases)) {
			search.found = append(search.found, indexKey{element: element, key: keys[0], index: aliases.index, source: loopSourceOf(*loops[0].Value)})
		}
		indexKeys(element.Children, transitionGroups.Has(element.TagName), search)
	}
}

var listPath = jsre.MustCompile(`^[$A-Z_a-z][$\w]*(?:\.[$A-Z_a-z][$\w]*)*$`, "")

var rowMovingMethods = jskit.NewSet("splice", "unshift", "shift", "sort", "reverse")

// Segments that reach the same list by another route: component state, props and a ref's value.
func listSegments(path []string) string {
	kept := []string{}
	for index, segment := range path {
		if segment == "value" || index == 0 && (segment == "this" || segment == "props") {
			continue
		}
		kept = append(kept, segment)
	}
	return strings.Join(kept, ".")
}

func memberPath(node *ast.Node) []string {
	node = callsyntax.SkipOuterExpressions(node)
	switch {
	case ast.IsIdentifier(node):
		return []string{node.Text()}
	case node.Kind == ast.KindThisKeyword:
		return []string{"this"}
	case ast.IsPropertyAccessExpression(node):
		if owner := memberPath(node.Expression()); owner != nil {
			return append(owner, node.Name().Text())
		}
	}
	return nil
}

// A parameter or local of a function other than `setup` is not the list the template loops over.
func isShadowed(node *ast.Node, name string) bool {
	for function := ast.FindAncestor(node.Parent, ast.IsFunctionLike); function != nil; function = ast.FindAncestor(function.Parent, ast.IsFunctionLike) {
		for _, parameter := range function.Parameters() {
			if ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == name {
				return true
			}
		}
		if function.Name() != nil && ast.IsIdentifier(function.Name()) && function.Name().Text() == "setup" {
			continue
		}
		declared := false
		var visit func(*ast.Node) bool
		visit = func(child *ast.Node) bool {
			if ast.IsVariableDeclaration(child) && ast.IsIdentifier(child.Name()) && child.Name().Text() == name {
				declared = true
			}
			return declared || child.ForEachChild(visit)
		}
		function.ForEachChild(visit)
		if declared {
			return true
		}
	}
	return false
}

// movedLists are the lists the component's scripts remove from or reorder in place.
func movedLists(file string, text string) *jskit.Set[string] {
	moved := jskit.NewSet[string]()
	template.TemplateDocument(file, text, template.DialectVue, &template.TemplateDocumentOptions{
		Observers: &template.TemplateObservers{
			Script: func(source string, _ []*template.MarkupAttribute, _ int, _ int) {
				var visit func(*ast.Node) bool
				visit = func(node *ast.Node) bool {
					if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
						rowMovingMethods.Has(node.Expression().Name().Text()) {
						path := memberPath(node.Expression().Expression())
						if len(path) > 0 && (path[0] == "this" || !isShadowed(node, path[0])) {
							moved.Add(listSegments(path))
						}
					}
					return node.ForEachChild(visit)
				}
				parseSnippet("script.ts", source, core.ScriptKindTS).AsNode().ForEachChild(visit)
			},
		},
	})
	return moved
}

// loopSourceOf is the list expression of a `v-for` value that loopAliasesOf already matched.
func loopSourceOf(loop string) string {
	source, _ := vueIndexKeyLoop.Exec(loop).Group(2)
	return jskit.Trim(source)
}

// VueKeySources is what the rule reads about a template besides its markup.
type VueKeySources struct {
	ReadAttributes ReadAttributes
	Numeric        *jskit.Set[string]
	Scopes         VueLoopScopes
}

// VueIndexKeyFindings is the vue-index-as-key findings of a Vue template.
func VueIndexKeyFindings(text string, document *template.MarkupDocument, at Position, sources VueKeySources) []*rule.Finding {
	search := indexKeySearch{readAttributes: sources.ReadAttributes, numeric: sources.Numeric, scopes: sources.Scopes}
	indexKeys(document.Roots, false, &search)
	findings := make([]*rule.Finding, 0, len(search.found))
	var moved *jskit.Set[string]
	for _, entry := range search.found {
		position := at(entry.element, entry.key)
		finding := rule.NewFinding(
			document.File,
			position.Line,
			position.Column,
			vueIndexKeyRule,
			"This `v-for` is keyed by its index `"+entry.index+"`, which ties each row to its position: when items are inserted, removed or reordered, Vue patches the rows in place, so form input, bound values and transitions stay with the position instead of the item. Key it by a stable identifier from the item.",
		)
		if moved == nil {
			moved = movedLists(document.File, text)
		}
		if listPath.Test(entry.source) && moved.Has(listSegments(strings.Split(entry.source, "."))) {
			finding.Set("confidence", "confirmed")
			finding.Set("confidenceReason", evidence.MovedStatefulRows)
		}
		findings = append(findings, finding)
	}
	return findings
}
