package frontendlifecycle

// Vue Options API hooks for vue-watch-missing-cleanup: which `mounted` and teardown hooks are in effect after spreads,
// what each teardown runs, and whether it may release a resource that `mounted` started.

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Never mutated after initialisation. The order is the insertion order of the TS Set.
var vueOptionsTeardownHooks = []string{"beforeUnmount", "unmounted", "beforeDestroy", "destroyed"}

// TeardownBody is the TS type `Node | 'unknown'`: Unknown is the string 'unknown', otherwise Node is the body.
type TeardownBody struct {
	Node    *ast.Node
	Unknown bool
}

func OptionsHookBody(property *ast.Node) *ast.Node {
	if ast.IsMethodDeclaration(property) {
		return property.Body()
	}
	if !ast.IsPropertyAssignment(property) {
		return nil
	}
	value := callsyntax.SkipOuterExpressions(property.Initializer())
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return value.Body()
	}
	return nil
}

// A computed key may name any hook, so it leaves the options unknown.
func addOption(effective *jskit.Map[string, *ast.Node], property *ast.Node) bool {
	name, ok := perfanalysis.PropertyName(property)
	if ok {
		effective.Set(name, property)
	}
	return ok
}

// Each spread object's answer, so a file with many components spreading the same object is walked once per object.
var onlySpreadBySymbol = rule.NewKey[map[*ast.Symbol]bool]("frontendlifecycle.onlySpreadBySymbol")

// True when the file uses the object `name` holds only by spreading it, so no write can add or remove a hook first.
func onlySpread(name *ast.Node, checkerAdapter *checker.Checker) bool {
	symbol := sharedmisc.SymbolOf(name, checkerAdapter)
	if symbol == nil {
		return false
	}
	answers := onlySpreadBySymbol.InChecker(checkerAdapter, func() map[*ast.Symbol]bool { return map[*ast.Symbol]bool{} })
	if known, found := answers[symbol]; found {
		return known
	}
	other := false
	collections.WalkAll(ast.GetSourceFileOfNode(name).AsNode(), func(node *ast.Node) {
		if other || !ast.IsIdentifier(node) || node.Text() != name.Text() || sharedmisc.SymbolOf(node, checkerAdapter) != symbol {
			return
		}
		parent := tsx.Parent(node)
		other = !ast.IsSpreadAssignment(parent) && !(ast.IsVariableDeclaration(parent) && parent.Name() == node)
	})
	answers[symbol] = !other
	return !other
}

// The properties a spread adds: those of a local `const` object literal the file only spreads. Any other spread may
// supply or replace any hook, so its properties are unknown (ok == false).
func spreadProperties(spread *ast.Node, checkerAdapter *checker.Checker) ([]*ast.Node, bool) {
	expression := callsyntax.SkipOuterExpressions(spread.Expression())
	if ast.IsIdentifier(expression) && !onlySpread(expression, checkerAdapter) {
		return nil, false
	}
	source := expression
	if ast.IsIdentifier(expression) {
		source = sharedmisc.ConstInitializer(expression, checkerAdapter)
	}
	if source == nil || !ast.IsObjectLiteralExpression(source) {
		return nil, false
	}
	for _, property := range source.Properties() {
		if ast.IsSpreadAssignment(property) {
			return nil, false
		}
	}
	return source.Properties(), true
}

// The option properties in effect, later keys replacing earlier ones, or nil when a spread or computed key
// leaves them unknown.
func EffectiveOptions(options *ast.Node, checkerAdapter *checker.Checker) *jskit.Map[string, *ast.Node] {
	effective := jskit.NewMap[string, *ast.Node]()
	for _, property := range options.Properties() {
		added := []*ast.Node{property}
		if ast.IsSpreadAssignment(property) {
			spreadAdded, ok := spreadProperties(property, checkerAdapter)
			if !ok {
				return nil
			}
			added = spreadAdded
		}
		for _, item := range added {
			if !addOption(effective, item) {
				return nil
			}
		}
	}
	return effective
}

// The body of a teardown hook, or 'unknown' when it is a value whose function cannot be read here, such as an imported
// `beforeUnmount: cleanup` or a factory call.
func teardownBody(property *ast.Node, checkerAdapter *checker.Checker) TeardownBody {
	if inline := OptionsHookBody(property); inline != nil {
		return TeardownBody{Node: inline}
	}
	var reference *ast.Node
	if ast.IsShorthandPropertyAssignment(property) {
		reference = property.Name()
	} else if ast.IsPropertyAssignment(property) {
		reference = callsyntax.SkipOuterExpressions(property.Initializer())
	}
	if reference != nil {
		return CleanupBody(reference, checkerAdapter)
	}
	return TeardownBody{Unknown: true}
}

func CleanupBody(reference *ast.Node, checkerAdapter *checker.Checker) TeardownBody {
	if ast.IsArrowFunction(reference) || ast.IsFunctionExpression(reference) {
		return TeardownBody{Node: reference.Body()}
	}
	if !ast.IsIdentifier(reference) {
		return TeardownBody{Unknown: true}
	}
	var declaration *ast.Node
	if symbol := sharedmisc.SymbolOf(reference, checkerAdapter); symbol != nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration == nil || ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(reference) {
		return TeardownBody{Unknown: true}
	}
	if ast.IsFunctionDeclaration(declaration) && declaration.Body() != nil {
		return TeardownBody{Node: declaration.Body()}
	}
	initializer := sharedmisc.ConstInitializer(reference, checkerAdapter)
	if initializer != nil && (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) {
		// A function expression always has a body, so the TS `initializer.body` is never undefined here.
		return TeardownBody{Node: initializer.Body()}
	}
	return TeardownBody{Unknown: true}
}

var vueReleaseMethods = jskit.NewSet("clearInterval", "removeEventListener", "close", "disconnect", "unsubscribe")

func VueReleaseName(call *ast.Node, checkerAdapter *checker.Checker) (string, bool) {
	name, ok := collections.CalleeName(call)
	// Browser timeouts and intervals share an ID pool. The handle still has to match.
	if ok && name == "clearTimeout" && IsTimerGlobal(call.Expression(), checkerAdapter) {
		return "clearInterval", true
	}
	return name, ok
}

// A directly called local closure shares the hook's bindings. Parameterized helpers need
// argument substitution, so leave those calls opaque.
func invokedBody(call *ast.Node, checkerAdapter *checker.Checker) *ast.Node {
	callee := AliasTarget(call.Expression(), checkerAdapter)
	if callee == nil {
		return nil
	}
	target := callee
	if ast.IsIdentifier(callee) {
		target = sharedmisc.ConstInitializer(callee, checkerAdapter)
		if target == nil {
			if symbol := sharedmisc.SymbolOf(callee, checkerAdapter); symbol != nil {
				target = symbol.ValueDeclaration
			}
		}
	}
	if target == nil || !(ast.IsFunctionDeclaration(target) || ast.IsArrowFunction(target) || ast.IsFunctionExpression(target)) {
		return nil
	}
	if len(tsx.Parameters(target)) > 0 ||
		hasAsteriskToken(target) ||
		coresyntaxast.IsAsyncFunction(target) ||
		ast.GetSourceFileOfNode(target) != ast.GetSourceFileOfNode(call) {
		return nil
	}
	return target.Body()
}

func conditionalBlock(call *ast.Node) *ast.Node {
	statement := tsx.Parent(call)
	if !ast.IsExpressionStatement(statement) {
		return nil
	}
	branch := statement
	if ast.IsBlock(tsx.Parent(statement)) {
		branch = tsx.Parent(statement)
	}
	condition := tsx.Parent(branch)
	if ast.IsIfStatement(condition) && !mayExit(branch) && ast.IsBlock(tsx.Parent(condition)) {
		return tsx.Parent(condition)
	}
	return nil
}

func canRepeat(first *ast.Node, next *ast.Node) bool {
	if !ast.IsExpressionStatement(tsx.Parent(first)) || !ast.IsExpressionStatement(tsx.Parent(next)) {
		return false
	}
	left := tsx.Parent(tsx.Parent(first))
	right := tsx.Parent(tsx.Parent(next))
	return (ast.IsBlock(left) && left == right) || conditionalBlock(first) == right || conditionalBlock(next) == left
}

func WalkVueExecution(root *ast.Node, checkerAdapter *checker.Checker, visit func(node *ast.Node)) {
	// Expand distinct calls in a straight-line block, but do not turn alternative
	// branches into repeated acquisitions or recursively expand the same call site.
	expanded := map[*ast.Node]bool{}
	firstCall := map[*ast.Node]*ast.Node{}
	// walk returns the TS `boolean | void`: true when the node always exits.
	var walk func(node *ast.Node) bool
	walk = func(node *ast.Node) bool {
		if node != root && ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsIfStatement(node) {
			ifStatement := node.AsIfStatement()
			test := callsyntax.SkipOuterExpressions(ifStatement.Expression)
			if test.Kind == ast.KindTrueKeyword {
				return walk(ifStatement.ThenStatement)
			}
			if test.Kind == ast.KindFalseKeyword {
				return ifStatement.ElseStatement != nil && walk(ifStatement.ElseStatement)
			}
			walk(ifStatement.Expression)
			thenExits := walk(ifStatement.ThenStatement)
			elseExits := ifStatement.ElseStatement != nil && walk(ifStatement.ElseStatement)
			return thenExits && elseExits
		}
		if ast.IsBlock(node) || ast.IsSourceFile(node) {
			for _, statement := range tsx.Statements(node) {
				if walk(statement) {
					return true
				}
			}
			return false
		}
		if ast.IsCallExpression(node) {
			if body := invokedBody(node, checkerAdapter); body != nil {
				for _, argument := range node.Arguments() {
					walk(argument)
				}
				first := firstCall[body]
				if expanded[node] || body == root {
					return false
				}
				if first != nil && !canRepeat(first, node) {
					return false
				}
				expanded[node] = true
				firstCall[body] = node
				walk(body)
				return false
			}
		}
		visit(node)
		tsx.ForEachChild(node, func(child *ast.Node) {
			walk(child)
		})
		return ast.IsReturnStatement(node) || ast.IsThrowStatement(node)
	}
	walk(root)
}

// Teardowns are the calls of the teardown bodies of one component, read once for all the resources it starts.
type Teardowns struct {
	// unknown marks a body or a call that the rule cannot read.
	unknown bool
	// calls holds the calls by the release they are named after.
	calls      map[string][]*ast.Node
	timerCalls map[*ast.Symbol][]*ast.Node
	// helpers names the calls that are no known release.
	helpers map[string]bool
}

func ReadTeardowns(bodies []TeardownBody, checkerAdapter *checker.Checker) *Teardowns {
	teardowns := &Teardowns{calls: map[string][]*ast.Node{}, helpers: map[string]bool{}}
	for _, body := range bodies {
		if body.Unknown {
			teardowns.unknown = true
			return teardowns
		}
	}
	for _, body := range bodies {
		WalkVueExecution(body.Node, checkerAdapter, func(node *ast.Node) {
			if !ast.IsCallExpression(node) {
				return
			}
			name, ok := VueReleaseName(node, checkerAdapter)
			if !ok {
				teardowns.unknown = true
				return
			}
			teardowns.calls[name] = append(teardowns.calls[name], node)
			if !vueReleaseMethods.Has(name) {
				teardowns.helpers[name] = true
			}
		})
	}
	return teardowns
}

// MayRelease: a teardown may release the resource when it calls that release or any helper whose effect is not known
// (`this.stopPolling()`); one that only releases other kinds of resource, or calls nothing, leaves it running.
func (teardowns *Teardowns) MayRelease(release string, target *ast.Node, checkerAdapter *checker.Checker, matches func(call *ast.Node) bool) bool {
	if teardowns.unknown || len(teardowns.helpers) > 1 || len(teardowns.helpers) == 1 && !teardowns.helpers[release] {
		return true
	}
	calls := teardowns.calls[release]
	if release == "clearInterval" && len(calls) > 1 {
		if binding := timerBinding(target, checkerAdapter); binding != nil {
			calls = teardowns.timerCandidates(calls, binding, checkerAdapter)
		}
	}
	return slices.ContainsFunc(calls, matches)
}

func timerBinding(handle *ast.Node, checkerAdapter *checker.Checker) *ast.Symbol {
	target := AliasTarget(handle, checkerAdapter)
	if target == nil || !ast.IsIdentifier(target) {
		return nil
	}
	return checkerAdapter.GetSymbolAtLocation(target)
}

// SameSnapshot requires identical symbols for identifiers. Narrow the candidates
// once per scope, leaving the exact snapshot and global timer checks to matches.
func (teardowns *Teardowns) timerCandidates(calls []*ast.Node, binding *ast.Symbol, checkerAdapter *checker.Checker) []*ast.Node {
	if teardowns.timerCalls == nil {
		teardowns.timerCalls = make(map[*ast.Symbol][]*ast.Node)
		for _, call := range calls {
			args := tsx.Arguments(call)
			if len(args) == 0 {
				continue
			}
			if symbol := timerBinding(args[0], checkerAdapter); symbol != nil {
				teardowns.timerCalls[symbol] = append(teardowns.timerCalls[symbol], call)
			}
		}
	}
	return teardowns.timerCalls[binding]
}

// The bodies of the teardown hooks in effect.
func TeardownBodies(effective *jskit.Map[string, *ast.Node], checkerAdapter *checker.Checker) []TeardownBody {
	var bodies []TeardownBody
	for _, hook := range vueOptionsTeardownHooks {
		if property, ok := effective.Get(hook); ok {
			bodies = append(bodies, teardownBody(property, checkerAdapter))
		}
	}
	return bodies
}
