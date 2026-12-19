// Port of lib/security/request-forgery/parsed-host-guard.ts.
//
// A URL whose parsed host passed a fixed allowlist before the sink:
//
//	let host = ''; try { host = new URL(String(target)).hostname } catch { return }
//	if (!/^(api\.example\.com|cdn\.example\.com)$/.test(host)) return;
//	redirect(target);
//
// The guard parses the same value the sink uses, through `const` aliases and `String(...)`, and the
// allowlist names whole hosts, so a link cannot pick another site.
package requestforgeryupload

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taint"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var hostFields = map[string]bool{"hostname": true, "host": true, "origin": true}

// `^host$` or `^(host|host)$` where each host is letters, digits, `-` and escaped dots.
var fixedHostAlternation = jsre.MustCompile(`^\^(?:(?:\(\?:|\()((?:[\w-]|\\\.)+(?:\|(?:[\w-]|\\\.)+)*)\)|((?:[\w-]|\\\.)+))\$$`, "")

// valueRootBinding is `ValueRoot` of parsed-host-guard.ts (named apart from the valueRoot function): the binding a value
// is read from, and the aliases it was copied through.
type valueRootBinding struct {
	symbol      *ast.Symbol
	declaration *ast.Node
	checkpoints []*ast.Node
}

// startOf is node.getStart() of a node in its own source file.
func startOf(node *ast.Node) int {
	return tsx.Start(ast.GetSourceFileOfNode(node), node)
}

// `String(value)`: the URL parser and HTTP clients convert a non-string target to the same text.
func stringArgument(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(node) || len(node.Arguments()) != 1 {
		return nil
	}
	if coresyntaxast.IsUnshadowedGlobal(securitybindings.StripExpression(tsx.Unreparse(node.Expression())), "String", typeChecker) {
		return node.Arguments()[0]
	}
	return nil
}

func valueRoot(node *ast.Node, typeChecker *checker.Checker, checkpoints []*ast.Node) *valueRootBinding {
	value := securitybindings.StripExpression(node)
	if converted := stringArgument(value, typeChecker); converted != nil {
		return valueRoot(converted, typeChecker, checkpoints)
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	// `const a = b; const b = a;` would copy forever.
	if symbol == nil || declaration == nil || slices.Contains(checkpoints, declaration) {
		return nil
	}
	initializer := sharedmisc.ConstInitializer(value, typeChecker)
	if initializer != nil {
		copied := valueRoot(initializer, typeChecker, append(slices.Clone(checkpoints), declaration))
		if copied != nil {
			return copied
		}
	}
	return &valueRootBinding{symbol: symbol, declaration: declaration, checkpoints: checkpoints}
}

func isWrite(node *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if node.Text() != symbol.Name || !ast.IsAssignmentTarget(node) {
		return false
	}
	var written *ast.Symbol
	if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) {
		written = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		written = typeChecker.GetSymbolAtLocation(node)
	}
	return written == symbol
}

// Every write to the binding happens in its own function, before `position`.
func settledBefore(symbol *ast.Symbol, declaration *ast.Node, position int, typeChecker *checker.Checker) bool {
	if ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
		return true
	}
	scope := secmisc.ScopeOf(declaration)
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && isWrite(node, symbol, typeChecker) {
			return startOf(node) >= position || secmisc.ScopeOf(node) != scope
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return !visit(scope)
}

// A loop around the sink that does not also hold the declaration could reuse a value from an earlier
// iteration.
func loopBetween(declaration *ast.Node, sink *ast.Node) bool {
	for node := tsx.Parent(sink); node != nil; node = tsx.Parent(node) {
		if node.Pos() <= declaration.Pos() && declaration.End() <= node.End() {
			return false
		}
		if ast.IsIterationStatement(node, false) {
			return true
		}
	}
	return false
}

// `new URL(value).hostname`, or `.hostname` of a `const` holding `new URL(value)`: the parsed value.
func parsedHostSource(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	access := securitybindings.StripExpression(node)
	if !ast.IsPropertyAccessExpression(access) || !hostFields[access.Name().Text()] {
		return nil
	}
	parsed := securitybindings.StripExpression(tsx.Unreparse(access.Expression()))
	if ast.IsIdentifier(parsed) {
		symbol := typeChecker.GetSymbolAtLocation(parsed)
		initializer := sharedmisc.ConstInitializer(parsed, typeChecker)
		var declaration *ast.Node
		if symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if symbol == nil || initializer == nil || declaration == nil || !settledFields(symbol, declaration, typeChecker) {
			return nil
		}
		parsed = initializer
	}
	if !ast.IsNewExpression(parsed) || len(tsx.Arguments(parsed)) != 1 {
		return nil
	}
	if taintpath.IsUrlConstructor(securitybindings.StripExpression(tsx.Unreparse(parsed.Expression())), typeChecker, "URL") {
		return parsed
	}
	return nil
}

// No `url.hostname = ...` can replace the parsed host.
func settledFields(symbol *ast.Symbol, declaration *ast.Node, typeChecker *checker.Checker) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
			receiver := securitybindings.StripExpression(tsx.Unreparse(node.Expression()))
			if ast.IsIdentifier(receiver) && typeChecker.GetSymbolAtLocation(receiver) == symbol && ast.IsAssignmentTarget(node) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return !visit(secmisc.ScopeOf(declaration))
}

// hostValueBinding is `HostValue` of parsed-host-guard.ts (named apart from the hostValue function): the value parsed
// into the guarded host, and what the host holds if no parse ran. hasFallback is false where the TS `fallback` is
// undefined.
type hostValueBinding struct {
	parses      []*ast.Node
	fallback    string
	hasFallback bool
}

// The parses a host binding can hold at `sink`: a `const` of one parse, or a `let` that starts empty
// (or undefined) and is only ever assigned parses in its own function.
func hostValue(node *ast.Node, sink *ast.Node, typeChecker *checker.Checker) *hostValueBinding {
	if direct := parsedHostSource(node, typeChecker); direct != nil {
		return &hostValueBinding{parses: []*ast.Node{direct}}
	}
	value := securitybindings.StripExpression(node)
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if symbol == nil || declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return nil
	}
	if declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
		var parse *ast.Node
		if declaration.Initializer() != nil {
			parse = parsedHostSource(declaration.Initializer(), typeChecker)
		}
		if parse == nil {
			return nil
		}
		return &hostValueBinding{parses: []*ast.Node{parse}}
	}
	var initial *ast.Node
	if declaration.Initializer() != nil {
		initial = securitybindings.StripExpression(declaration.Initializer())
	}
	if (initial != nil && !ast.IsStringLiteralLike(initial)) || secmisc.ScopeOf(declaration) != secmisc.ScopeOf(sink) {
		return nil
	}
	if loopBetween(declaration, sink) {
		return nil
	}
	fallback := "undefined"
	if initial != nil {
		fallback = jskit.ToLowerCase(initial.Text())
	}
	return hostWrites(symbol, declaration, value, typeChecker, fallback)
}

func hostWrites(symbol *ast.Symbol, declaration *ast.Node, guardRead *ast.Node, typeChecker *checker.Checker, fallback string) *hostValueBinding {
	scope := secmisc.ScopeOf(declaration)
	var parses []*ast.Node
	unknownWrite := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && isWrite(node, symbol, typeChecker) {
			assignment := tsx.Parent(node)
			var parse *ast.Node
			if ast.IsBinaryExpression(assignment) &&
				assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
				tsx.Unreparse(assignment.AsBinaryExpression().Left) == node &&
				secmisc.ScopeOf(node) == scope &&
				startOf(node) < startOf(guardRead) {
				parse = parsedHostSource(assignment.AsBinaryExpression().Right, typeChecker)
			}
			if parse != nil {
				parses = append(parses, parse)
			} else {
				unknownWrite = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	if unknownWrite || len(parses) == 0 {
		return nil
	}
	return &hostValueBinding{parses: parses, fallback: fallback, hasFallback: true}
}

// The fixed hosts a regex literal accepts, or ok false when it can match anything else.
func regexHosts(node *ast.Node, typeChecker *checker.Checker) (hosts []string, ok bool) {
	regex := securitybindings.StripExpression(node)
	if ast.IsIdentifier(regex) {
		if initializer := sharedmisc.ConstInitializer(regex, typeChecker); initializer != nil {
			regex = initializer
		}
	}
	if !ast.IsRegularExpressionLiteral(regex) {
		return nil, false
	}
	literal := regex.Text()
	end := strings.LastIndex(literal, "/")
	// `/^i?$/.test(flags)`: the flags are nothing or `i`.
	if flags := literal[end+1:]; flags != "" && flags != "i" {
		return nil, false
	}
	match := fixedHostAlternation.Exec(literal[1:end])
	if match == nil {
		return nil, false
	}
	alternatives, matched := match.Group(1)
	if !matched {
		alternatives, matched = match.Group(2)
	}
	if !matched {
		return nil, false
	}
	for _, host := range strings.Split(alternatives, "|") {
		hosts = append(hosts, jskit.ToLowerCase(strings.ReplaceAll(host, `\.`, ".")))
	}
	return hosts, true
}

func literalList(node *ast.Node, typeChecker *checker.Checker) (hosts []string, ok bool) {
	list := securitybindings.StripExpression(node)
	if ast.IsIdentifier(list) {
		initializer := taint.UnmodifiedListInitializer(list, typeChecker)
		if initializer == nil {
			return nil, false
		}
		list = initializer
	}
	if ast.IsNewExpression(list) && coresyntaxast.IsUnshadowedGlobal(securitybindings.StripExpression(tsx.Unreparse(list.Expression())), "Set", typeChecker) {
		if arguments := tsx.Arguments(list); len(arguments) == 1 {
			list = securitybindings.StripExpression(arguments[0])
		}
	}
	if !ast.IsArrayLiteralExpression(list) {
		return nil, false
	}
	hosts = []string{}
	for _, element := range list.Elements() {
		element = tsx.Unreparse(element)
		if !ast.IsStringLiteralLike(element) {
			return nil, false
		}
		hosts = append(hosts, jskit.ToLowerCase(element.Text()))
	}
	return hosts, true
}

// allowlist is `Allowlist` of parsed-host-guard.ts: a condition that, when it has `truth`, pins `subject` to one of `allowed`.
type allowlist struct {
	subject *ast.Node
	allowed []string
}

func allowlistCheck(condition *ast.Node, truth bool, typeChecker *checker.Checker) *allowlist {
	if ast.IsCallExpression(condition) && len(condition.Arguments()) == 1 && truth {
		callee := securitybindings.StripExpression(tsx.Unreparse(condition.Expression()))
		if !ast.IsPropertyAccessExpression(callee) {
			return nil
		}
		subject := condition.Arguments()[0]
		method := callee.Name().Text()
		var allowed []string
		var ok bool
		if method == "test" {
			allowed, ok = regexHosts(tsx.Unreparse(callee.Expression()), typeChecker)
		} else if method == "has" || method == "includes" {
			allowed, ok = literalList(tsx.Unreparse(callee.Expression()), typeChecker)
		}
		if !ok {
			return nil
		}
		return &allowlist{subject: subject, allowed: allowed}
	}
	if !ast.IsBinaryExpression(condition) {
		return nil
	}
	equality := ast.KindExclamationEqualsEqualsToken
	if truth {
		equality = ast.KindEqualsEqualsEqualsToken
	}
	binary := condition.AsBinaryExpression()
	if binary.OperatorToken.Kind != equality {
		return nil
	}
	left, right := securitybindings.StripExpression(binary.Left), securitybindings.StripExpression(binary.Right)
	if ast.IsStringLiteralLike(right) {
		return &allowlist{subject: left, allowed: []string{jskit.ToLowerCase(right.Text())}}
	}
	if ast.IsStringLiteralLike(left) {
		return &allowlist{subject: right, allowed: []string{jskit.ToLowerCase(left.Text())}}
	}
	return nil
}

func IsParsedHostAllowlisted(sink *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	used := valueRoot(target, typeChecker, nil)
	if used == nil {
		return false
	}
	return taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
		check := allowlistCheck(condition, truth, typeChecker)
		var host *hostValueBinding
		if check != nil {
			host = hostValue(check.subject, sink, typeChecker)
		}
		if check == nil || host == nil || (host.hasFallback && slices.Contains(check.allowed, host.fallback)) {
			return false
		}
		for _, parse := range host.parses {
			arguments := tsx.Arguments(parse)
			var parsed *valueRootBinding
			if len(arguments) > 0 {
				parsed = valueRoot(arguments[0], typeChecker, nil)
			}
			if parsed == nil || parsed.symbol != used.symbol {
				return false
			}
			checkpoints := append([]*ast.Node{parse}, parsed.checkpoints...)
			checkpoints = append(checkpoints, used.checkpoints...)
			first := startOf(checkpoints[0])
			for _, checkpoint := range checkpoints[1:] {
				first = min(first, startOf(checkpoint))
			}
			if !settledBefore(used.symbol, used.declaration, first, typeChecker) {
				return false
			}
		}
		return true
	})
}
