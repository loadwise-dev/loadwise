package coreautofocus

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A delegating handler often leaves the lookup to a helper, `if (openLinkOf(event)) return`, or is made by one,
// `onClick={linkHandler(open)}`. The helper stands in the same file or in one that is imported by a relative path.

// helperReading is what a helper that was handed the click does when the click hit no control.
type helperReading struct {
	// served: it acts, and only for a control.
	served bool
	// tells: its answer is true only for a control.
	tells bool
}

// The most helpers that are followed from one handler into another.
const helperDepth = 3

// helperReadings remembers the helpers of one handler, which the same condition asks for several times.
type helperReadings map[helperCall]helperReading

type helperCall struct {
	function *ast.Node
	place    int
	// isEvent: it was handed the event, not what was clicked.
	isEvent bool
}

// helper reads the function a call runs with the event or with what was clicked.
func (reader *clickReader) helper(call *ast.Node) helperReading {
	call = bareExpression(call)
	if call == nil || !ast.IsCallExpression(call) || !ast.IsIdentifier(bareExpression(call.Expression())) || reader.depth >= helperDepth {
		return helperReading{}
	}
	for place, argument := range tsx.Arguments(call) {
		isEvent := reader.event != "" && referencePath(argument) == reader.event
		if !isEvent && !reader.isClicked(argument) {
			continue
		}
		function, code := reader.code.reachedFunction(calledName(call), reader.controls.context)
		if function == nil || function.Body() == nil || place >= len(function.Parameters()) {
			return helperReading{}
		}
		called := helperCall{function, place, isEvent}
		known, read := reader.helpers[called]
		if !read {
			// A helper that calls itself is not followed.
			reader.helpers[called] = helperReading{}
			known = reader.readHelper(function, code, declaredIdentifier(function.Parameters()[place]), isEvent)
			reader.helpers[called] = known
		}
		return known
	}
	return helperReading{}
}

func (reader *clickReader) readHelper(function *ast.Node, code *componentCode, parameter string, isEvent bool) helperReading {
	if parameter == "" {
		return helperReading{}
	}
	inner := newClickReader(function, code, reader.controls)
	inner.helpers, inner.depth = reader.helpers, reader.depth+1
	if isEvent {
		inner.event = parameter
	} else {
		inner.clicked[parameter] = true
	}
	inner.function(function)
	if inner.unread || len(inner.actions) > 0 {
		return helperReading{}
	}
	// A promise is there whatever it answers.
	isPromise := ast.HasSyntacticModifier(function, ast.ModifierFlagsAsync)
	return helperReading{served: inner.served, tells: !inner.answersOthers && !isPromise}
}

func newClickReader(function *ast.Node, code *componentCode, controls controlFinder) *clickReader {
	controls.addressRead = readsHref(function)
	return &clickReader{controls: controls, code: code, clickNames: newClickNames(), helpers: helperReadings{}}
}

// function reads the whole body, where an expression is also what the function answers.
func (reader *clickReader) function(function *ast.Node) {
	if body := function.Body(); ast.IsBlock(body) {
		reader.sequence(tsx.Statements(body))
	} else {
		reader.returned(body)
	}
}

// returned notes an answer that a click on no control can get too, unless that answer is false.
func (reader *clickReader) returned(value *ast.Node) {
	if value == nil {
		return
	}
	reader.expression(value)
	reader.answersOthers = reader.answersOthers || !isNothing(value) && !reader.given(value)
}

// onlyAnswers: evaluating the expression changes nothing when the click hit no control.
func (reader *clickReader) onlyAnswers(expression *ast.Node) bool {
	if expression == nil || onlyAnswers(expression) {
		return true
	}
	expression = bareExpression(expression)
	switch {
	case ast.IsBinaryExpression(expression) && isShortCircuit(expression):
		operation := expression.AsBinaryExpression()
		skipsRight := operation.OperatorToken.Kind == ast.KindAmpersandAmpersandToken && reader.given(operation.Left)
		return reader.onlyAnswers(operation.Left) && (skipsRight || reader.onlyAnswers(operation.Right))
	case isNegation(expression):
		return reader.onlyAnswers(expression.AsPrefixUnaryExpression().Operand)
	case ast.IsCallExpression(expression):
		reading := reader.helper(expression)
		return reading.served || reading.tells
	}
	return false
}

func isShortCircuit(expression *ast.Node) bool {
	operator := expression.AsBinaryExpression().OperatorToken.Kind
	return operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken || operator == ast.KindQuestionQuestionToken
}

// reachedFunction is the function a name of this module stands for, declared here or in the module it is imported from,
// with the module that declares it.
func (code *componentCode) reachedFunction(name string, context *RuleContext) (*ast.Node, *componentCode) {
	imported, isImported := code.imports[name]
	if !isImported {
		return code.settledFunction(name), code
	}
	if imported.name == defaultExport || len(code.variables[name]) > 0 || !strings.HasPrefix(imported.module, ".") {
		return nil, nil
	}
	module := moduleCode(tspath.CombinePaths(code.folderOf(context), imported.module), context)
	if module == nil {
		return nil, nil
	}
	return module.settledFunction(imported.name), module
}

// folderOf is the folder of the module, which for the document itself is not kept in its code.
func (code *componentCode) folderOf(context *RuleContext) string {
	if code.folder != "" || context.FileSystem == nil {
		return code.folder
	}
	file := context.Document.SourcePath
	if file == "" {
		file = system.AbsolutePath(context.FileSystem, context.Document.File)
	}
	return tspath.GetDirectoryPath(tspath.NormalizePath(file))
}

type moduleCodeKey struct{ stem string }

// moduleCode is what a project file declares, read once per document, nil when it is not found.
func moduleCode(stem string, context *RuleContext) *componentCode {
	stem = tspath.NormalizePath(stem)
	if context.FileSystem == nil || !tspath.IsRootedDiskPath(stem) {
		return nil
	}
	return context.Document.Memo(moduleCodeKey{stem}, func() any {
		source := readModule(context, stem)
		if source == "" {
			return (*componentCode)(nil)
		}
		file := parseCode(source, core.ScriptKindTS)
		if file == nil {
			file = parseCode(source, core.ScriptKindTSX)
		}
		if file == nil {
			return (*componentCode)(nil)
		}
		code := newComponentCode()
		code.parsed, code.folder = true, tspath.GetDirectoryPath(stem)
		tsx.ForEachDescendant(file.AsNode(), code.declare)
		return code
	}).(*componentCode)
}

// A handler that is made right where it is given, `onClick={linkHandler(open)}`. In a template such a call is the action.
var madeInPlace = regexp.MustCompile(`^([A-Za-z_$][\w$]*)\([^()]*\)$`)

// madeHandler is the function that another one returns as the click handler, with the module that declares it.
func madeHandler(name, handler string, context *RuleContext) (*ast.Node, *componentCode) {
	code := codeOf(context)
	maker := ""
	if made := madeInPlace.FindStringSubmatch(strings.TrimSpace(handler)); made != nil && isScriptFile(context.Document.File) {
		maker = made[1]
	} else if declared := code.variables[name]; name != "" && len(declared) == 1 && ast.IsVariableDeclaration(declared[0]) && ast.IsVarConst(declared[0]) {
		if value := valueOf(declared); value != nil && ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) {
			maker = calledName(value)
		}
	}
	if maker == "" {
		return nil, nil
	}
	function, module := code.reachedFunction(maker, context)
	return returnedFunction(function), module
}

// returnedFunction is the only thing the function can return, when that is a function written there.
func returnedFunction(function *ast.Node) *ast.Node {
	if function == nil || function.Body() == nil {
		return nil
	}
	body := function.Body()
	if !ast.IsBlock(body) {
		return memoizedFunction(bareExpression(body))
	}
	statements := tsx.Statements(body)
	for index, statement := range statements {
		if ast.IsReturnStatement(statement) && index == len(statements)-1 {
			return memoizedFunction(bareExpression(statement.Expression()))
		}
		if !ast.IsVariableStatement(statement) {
			return nil
		}
	}
	return nil
}
