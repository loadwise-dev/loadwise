// angular-template-method-call: a template binding that calls a component method (or reads a
// getter) whose body loops over a collection. Angular re-evaluates every binding on each change
// detection pass, so the loop reruns even when nothing it reads has changed.
package frontendfrontend2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendfrontend"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Array methods that visit every element (or sort them) each time they run.
var iteratingArrayMethods = jskit.NewSet(
	"every",
	"filter",
	"find",
	"findIndex",
	"findLast",
	"findLastIndex",
	"flatMap",
	"forEach",
	"map",
	"reduce",
	"reduceRight",
	"some",
	"sort",
	"toSorted",
)

// Interpolations, then property, `bind-` and structural attribute values. Event bindings `(click)` run only on
// their event, so they are never read.
var boundAttribute = jsre.MustCompile(`\s(?:\[[^\]\s(=]+\]|bind-[\w.-]+|\*[\w-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')`, "g")
var controlFlowBlock = jsre.MustCompile(`@(?:else\s+if|if|switch|case|for|defer)\s*\(`, "g")
var letDeclaration = jsre.MustCompile(`@let\s+[$\w]+\s*=([^;]*);`, "g")

// The pipe name after a single `|` (`amount | currency`) names a pipe, never a component member; `||` is not a pipe.
var pipeName = jsre.MustCompile(`((?<!\|)\|(?!\|))\s*[$A-Z_a-z][$\w]*`, "g")

func isLoopStatement(node *ast.Node) bool {
	return ast.IsForStatement(node) ||
		ast.IsForOfStatement(node) ||
		ast.IsForInStatement(node) ||
		ast.IsWhileStatement(node) ||
		ast.IsDoStatement(node)
}

// `this.other()` or `this.other`: a member the body uses, so a cheap wrapper around a loop counts too. ok is false
// where the TS returns undefined.
func thisMemberName(node *ast.Node) (string, bool) {
	access, ok := coresyntaxast.MemberAccess(node)
	if !ok || skipOuterExpressions(access.Receiver).Kind != ast.KindThisKeyword {
		return "", false
	}
	return access.Name, true
}

// A getter runs when read; a method runs only when called, so `return this.calculate;` hands back the function.
func runsMember(node *ast.Node, member *ast.Node) bool {
	if ast.IsGetAccessorDeclaration(member) {
		return true
	}
	target := sharedmisc.OutermostExpression(node)
	parent := tsx.Parent(target)
	return ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == target
}

// Nested functions are skipped: a callback the member only defines or returns does not run when the binding is read,
// while one passed to an iterating array method is already counted at its call.
func iteratesDirectly(body *ast.Node, typeChecker *checker.Checker) bool {
	iterates := false
	collections.WalkSkippingFunctions(body, func(node *ast.Node) {
		if iterates {
			return
		}
		if isLoopStatement(node) {
			iterates = true
		} else if ast.IsCallExpression(node) {
			callee, known := coresyntaxast.MemberAccess(skipOuterExpressions(node.Expression()))
			iterates = known && iteratingArrayMethods.Has(callee.Name) && collections.IsArrayValue(callee.Receiver, typeChecker)
		}
	})
	return iterates
}

// Instance methods and getters with a body that loop, directly or through another such member. The key order is the
// order the members are first met, which the findings follow.
func loopingMembers(classNode *ast.Node, typeChecker *checker.Checker) *jskit.Map[string, *ast.Node] {
	members := make([]*ast.Node, 0, len(classNode.Members()))
	indices := make(map[string]int, len(classNode.Members()))
	for _, member := range classNode.Members() {
		isCandidate := ast.IsMethodDeclaration(member) || ast.IsGetAccessorDeclaration(member)
		if !isCandidate || member.Body() == nil || !ast.IsIdentifier(member.Name()) {
			continue
		}
		modifiers := member.Modifiers()
		if modifiers != nil && slices.ContainsFunc(modifiers.Nodes, func(modifier *ast.Node) bool { return modifier.Kind == ast.KindStaticKeyword }) {
			continue
		}
		name := member.Name().Text()
		if index, found := indices[name]; found {
			members[index] = member
		} else {
			indices[name] = len(members)
			members = append(members, member)
		}
	}
	looping := jskit.NewMap[string, *ast.Node]()
	var direct []int
	for index, member := range members {
		if iteratesDirectly(member.Body(), typeChecker) {
			direct = append(direct, index)
		}
	}
	if len(direct) == 0 {
		return looping
	}
	propagateLoops(members, indices, direct, looping)
	return looping
}

// Index calls once. Direct loops are reported first. A wrapper below a newly
// discovered member runs in the same pass, an earlier wrapper in the next.
func propagateLoops(members []*ast.Node, indices map[string]int, current []int, looping *jskit.Map[string, *ast.Node]) {
	pass := make([]int, len(members))
	for _, index := range current {
		pass[index] = 1
	}
	callers := make([][]int, len(members))
	// Most methods have no more than one direct caller.
	first := make([]int, len(members))
	for index, member := range members {
		if pass[index] != 0 {
			continue
		}
		collections.WalkSkippingFunctions(member.Body(), func(node *ast.Node) {
			name, ok := thisMemberName(node)
			if !ok {
				return
			}
			used, found := indices[name]
			if !found || !runsMember(node, members[used]) {
				return
			}
			if callers[used] == nil {
				callers[used] = first[used : used : used+1]
			}
			callers[used] = append(callers[used], index)
		})
	}
	var next []int
	scheduleCallers := func(target, round int) {
		for _, caller := range callers[target] {
			if pass[caller] != 0 && pass[caller] <= round {
				continue
			}
			if round > 1 && caller > target {
				pass[caller] = round
				current = append(current, caller)
			} else if pass[caller] == 0 {
				pass[caller] = round + 1
				next = append(next, caller)
			}
		}
	}
	for round := 1; len(current) > 0; round++ {
		for cursor := 0; cursor < len(current); cursor++ {
			target := current[cursor]
			if pass[target] == round {
				scheduleCallers(target, round)
			}
		}
		slices.Sort(current)
		for _, index := range current {
			if pass[index] == round {
				member := members[index]
				looping.Set(member.Name().Text(), member)
			}
		}
		current, next = next, current[:0]
	}
}

// The text after an opening parenthesis up to its matching close. Offsets are byte offsets: every character the loop
// tests is ASCII.
func parenthesized(text string, start int) string {
	depth := 1
	var quote byte
	for index := start; index < len(text); index++ {
		if quote != 0 {
			if text[index] == '\\' {
				index++
			} else if text[index] == quote {
				quote = 0
			}
			continue
		}
		if text[index] == '\'' || text[index] == '"' || text[index] == '`' {
			quote = text[index]
			continue
		}
		if text[index] == '(' {
			depth++
		} else if text[index] == ')' {
			depth--
			if depth == 0 {
				return text[start:index]
			}
		}
	}
	return text[min(start, len(text)):]
}

func boundExpressions(template string) []string {
	text := frontendfrontend.HTML_COMMENT.Replace(template, func(match *jsre.Match) string { return "" })
	expressions := frontendfrontend.InterpolationExpressions(text)
	for _, match := range boundAttribute.All(text) {
		value, matched := match.Group(1)
		if !matched {
			value, _ = match.Group(2)
		}
		expressions = append(expressions, value)
	}
	for _, match := range controlFlowBlock.All(text) {
		expressions = append(expressions, parenthesized(text, match.Index+len(match.Groups[0])))
	}
	for _, match := range letDeclaration.All(text) {
		expressions = append(expressions, match.Groups[1])
	}
	normalized := make([]string, 0, len(expressions))
	for _, expression := range expressions {
		quoted := frontendfrontend.QUOTED_TEXT.Replace(expression, func(match *jsre.Match) string { return "''" })
		normalized = append(normalized, pipeName.Replace(quoted, func(match *jsre.Match) string { return match.Groups[1] }))
	}
	return normalized
}

// `total()` or `this.total()` for a method; any read of `total` for a getter.
func referencePattern(name string, member *ast.Node) *jsre.Regexp {
	escaped := system.EscapeRegExp(name)
	call := ""
	if ast.IsMethodDeclaration(member) {
		call = `\s*\(`
	}
	return jsre.MustCompile(`(?:(?<![.\w$])|(?<=(?<![.\w$])this\s*\.\s*))`+escaped+`(?![\w$])`+call, "g")
}

var objectKeyBefore = jsre.MustCompile(`[{,]\s*$`, "")
var objectKeyAfter = jsre.MustCompile(`^\s*:`, "")

// An object-literal key such as `total` in `[ngClass]="{ total: big }"` names a class, not the getter.
func readsMember(expression string, pattern *jsre.Regexp) bool {
	for _, match := range pattern.All(expression) {
		isObjectKey := objectKeyBefore.Test(expression[:match.Index]) &&
			objectKeyAfter.Test(expression[match.Index+len(match.Groups[0]):])
		if !isObjectKey {
			return true
		}
	}
	return false
}

// Only an explicit `ChangeDetectionStrategy.OnPush`; `.Default` keeps checking on every pass.
func isOnPush(metadata *ast.Node, typeChecker *checker.Checker) bool {
	property, unknown := changeDetectionProperty(metadata, typeChecker)
	if unknown || property == nil || !ast.IsPropertyAssignment(property) {
		return false
	}
	value := skipOuterExpressions(property.Initializer())
	if ast.IsIdentifier(value) {
		value = perfanalysis.InitializerOf(value, typeChecker)
	}
	if value == nil {
		return false
	}
	name, known := coresyntaxast.StaticMemberName(value)
	return known && name == "OnPush"
}

func templateTexts(metadata *ast.Node, external *frontendfrontend.ExternalTemplate) []string {
	texts := []string{}
	inline := frontendfrontend.MetadataProperty(metadata, "template")
	inlineText := ""
	if inline != nil {
		inlineText, _ = frontendfrontend.StringValueOf(inline.Initializer())
	}
	if inlineText != "" {
		texts = append(texts, inlineText)
	}
	if external != nil {
		texts = append(texts, external.Text)
	}
	return texts
}

func checkTemplateMethodCalls(classNode *ast.Node, metadata *ast.Node, template *frontendfrontend.ExternalTemplate, context *rule.Context) {
	texts := templateTexts(metadata, template)
	if len(texts) == 0 {
		return
	}
	looping := loopingMembers(classNode, context.Checker)
	if looping.Len() == 0 {
		return
	}
	locals := map[string]bool{}
	for _, text := range texts {
		for name := range frontendfrontend.AngularLocalNames(text) {
			locals[name] = true
		}
	}
	expressions := []string{}
	for _, text := range texts {
		expressions = append(expressions, boundExpressions(text)...)
	}
	onPush := isOnPush(metadata, context.Checker)
	looping.Each(func(name string, member *ast.Node) {
		if locals[name] {
			return
		}
		pattern := referencePattern(name, member)
		if !slices.ContainsFunc(expressions, func(expression string) bool { return readsMember(expression, pattern) }) {
			return
		}
		reference := name
		if ast.IsMethodDeclaration(member) {
			reference = name + "()"
		}
		reason := ""
		if onPush {
			reason = "With a non-default change detection strategy the binding reruns only when this component is checked; dismiss if the collection stays small."
		}
		context.Report(
			member.Name(),
			"angular-template-method-call",
			"The template binds `"+reference+"`, which loops over a collection, so Angular reruns that loop on every change detection pass of this component even when nothing it reads has changed. Compute the value once when its inputs change: a `computed()` signal, a field updated where the data changes, or a pure pipe.",
			reason,
			nil,
		)
	})
}
