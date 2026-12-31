package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A handler whose code was removed or commented out leaves a click that does nothing for a mouse either.

var calledHandler = regexp.MustCompile(`^(?:this\.)?([A-Za-z_$][\w$]*)(?:\([^()]*\))?;?$`)

type emptyFunctionsKey struct{}

// The head of a function right before its body, `pick = (row) => () => `.
var headBeforeBody = regexp.MustCompile(`([\w$]+)\s*(?:[=:]\s*)?(?:async\s*)?(?:function\s*)?\([^()]*\)\s*(?::\s*[\w<>\[\]| ]+)?(?:=>\s*)?(?:\([^()]*\)\s*=>\s*)?$`)

// The room the head of a function takes.
const functionLead = 200

// Blanks and comments up to the end of a block that holds nothing else.
var nothingInBlock = regexp.MustCompile(`^(?:\s|//[^\n]*\n|/\*(?:[^*]|\*[^/])*\*/)*\}`)

// namedLikeEmpty finds what may be an empty function, so that a script is parsed only when it has one. The text is
// searched for empty blocks first, since a pattern for whole functions is slow on a long page.
func namedLikeEmpty(context *RuleContext, name string) bool {
	return context.Document.Memo(emptyFunctionsKey{}, func() any {
		names := map[string]bool{}
		for _, source := range []string{context.Document.Text, ComponentScript(context)} {
			addEmptyFunctions(names, source)
		}
		return names
	}).(map[string]bool)[name]
}

func addEmptyFunctions(names map[string]bool, source string) {
	for index := range len(source) {
		if source[index] != '{' || index+1 == len(source) || !strings.ContainsRune(" \t\r\n/}", rune(source[index+1])) || !nothingInBlock.MatchString(source[index+1:]) {
			continue
		}
		if head := headBeforeBody.FindStringSubmatch(source[max(0, index-functionLead):index]); head != nil {
			names[head[1]] = true
		}
	}
}

// runsNoCode accepts a click on a function that is declared once in the component and has an empty body.
func runsNoCode(element *template.MarkupElement, context *RuleContext) bool {
	called := calledHandler.FindStringSubmatch(strings.TrimSpace(handlerSource(context.Document, template.AttributeNamed(element, "onclick"))))
	if called == nil || !namedLikeEmpty(context, called[1]) {
		return false
	}
	function := codeOf(context).settledFunction(called[1])
	return hasNoCode(function) && !isForSubclasses(function)
}

// settledFunction is the function a name of the component always stands for. A class field can get another one: from the
// parent as an input, or by an assignment, `registerOnTouched(run) { this.onTouched = run }`.
func (code *componentCode) settledFunction(name string) *ast.Node {
	if len(code.variables[name]) > 0 {
		return functionOf(code.variables[name])
	}
	members := code.members[name]
	if len(members) == 1 && (slices.ContainsFunc(code.assigned[name], func(value *ast.Node) bool { return !bindsMethod(value) }) ||
		ast.IsPropertyDeclaration(members[0]) && len(members[0].Decorators()) > 0) {
		return nil
	}
	return code.method(name)
}

// bindsMethod reads `this.pick = this.pick.bind(this)`.
func bindsMethod(value *ast.Node) bool {
	value = bareExpression(value)
	return ast.IsCallExpression(value) && calledName(value) == "bind"
}

// isForSubclasses: an abstract class leaves the method empty for the classes that extend it.
func isForSubclasses(function *ast.Node) bool {
	for parent := function.Parent; parent != nil; parent = parent.Parent {
		if ast.IsClassLike(parent) {
			return ast.HasSyntacticModifier(parent, ast.ModifierFlagsAbstract)
		}
	}
	return false
}

// hasNoCode also reads a handler that is made by a call, `const pick = (row) => () => {}`.
func hasNoCode(function *ast.Node) bool {
	if function == nil || function.Body() == nil {
		return false
	}
	body := function.Body()
	if ast.IsBlock(body) {
		return len(tsx.Statements(body)) == 0
	}
	return hasNoCode(memoizedFunction(bareExpression(body)))
}
