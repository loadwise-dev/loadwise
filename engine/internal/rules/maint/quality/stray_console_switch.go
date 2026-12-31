package quality

import (
	"cmp"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	diagnosticReason = "This message is printed only when a debug, verbose or development switch turns it on."
	silenceReason    = "Whoever runs this can turn the message off with a silent or quiet option."
)

var (
	diagnosticWords = jskit.NewSet("debug", "debugging", "verbose")
	devWords        = jskit.NewSet("dev", "development")
	quietWords      = jskit.NewSet("silent", "quiet")
	switchWords     = jskit.NewSet("is", "in", "enable", "enabled", "should", "use", "log", "logs", "logging", "show", "print", "mode", "env", "environment", "build", "flag", "node", "app")
	// `noDebug` and `skipVerbose` say what is off, so output behind them is not a diagnostic.
	negatingWords = jskit.NewSet("no", "not", "non", "disable", "disabled", "skip")
	falseTexts    = jskit.NewSet("", "0")
)

type consoleSwitchKey struct {
	name  string
	holds bool
}

type consoleSwitchCache map[consoleSwitchKey]string

// switchReason is why a condition with this outcome lets a message through only sometimes, or "" when its names do
// not say so: a switch for diagnostics that is on, such as isDev or options.verbose, or a silent option that is off.
func (switches consoleSwitchCache) switchReason(condition *ast.Node, holds bool) string {
	condition = unwrapParentheses(tsx.Unreparse(condition))
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return switches.switchReason(condition.AsPrefixUnaryExpression().Operand, !holds)
	}
	if ast.IsBinaryExpression(condition) {
		binary := condition.AsBinaryExpression()
		joined := ast.KindAmpersandAmpersandToken
		if !holds {
			joined = ast.KindBarBarToken
		}
		if binary.OperatorToken.Kind != joined {
			return ""
		}
		return cmp.Or(switches.switchReason(binary.Left, holds), switches.switchReason(binary.Right, holds))
	}
	if ast.IsCallExpression(condition) && len(tsx.Arguments(condition)) == 0 {
		condition = tsx.Unreparse(condition.Expression())
	}
	name := assignedName(condition)
	key := consoleSwitchKey{name: name, holds: holds}
	if reason, known := switches[key]; known {
		return reason
	}
	reason := ""
	switch {
	case holds && namesDiagnostics(name) && !isTurnedOnByFile(ast.GetSourceFileOfNode(condition), name):
		reason = diagnosticReason
	case !holds && consistsOf(name, quietWords) && !isNeverSilent(ast.GetSourceFileOfNode(condition), name):
		reason = silenceReason
	}
	switches[key] = reason
	return reason
}

func namesDiagnostics(name string) bool {
	words := nameWords(name)
	return slices.ContainsFunc(words, diagnosticWords.Has) && !slices.ContainsFunc(words, negatingWords.Has) || consistsOf(name, devWords)
}

// consistsOf is whether a name has one of the words and otherwise only words that switches have.
func consistsOf(name string, wanted *jskit.Set[string]) bool {
	words := nameWords(name)
	return slices.ContainsFunc(words, wanted.Has) &&
		!slices.ContainsFunc(words, func(word string) bool { return !wanted.Has(word) && !switchWords.Has(word) })
}

// assignedName is the last name in `debug`, `this.debug` or `options.debug`.
func assignedName(target *ast.Node) string {
	if ast.IsIdentifier(target) {
		return target.Text()
	}
	if ast.IsPropertyAccessExpression(target) {
		return target.Name().Text()
	}
	return ""
}

// isTurnedOnByFile is whether the file itself has the switch on, always or by default: `const debug = true`,
// `const config = { debug: 1 }` or `function save(job, debug = true)`.
func isTurnedOnByFile(sourceFile *ast.SourceFile, name string) bool {
	return maintanalysis.SearchNodes(sourceFile.AsNode(), func(node *ast.Node) model.WalkStep {
		if target, value := givenValue(node); value != nil && assignedName(target) == name && isTruthyLiteral(value) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// isNeverSilent finds `const silent = false`, which nobody can set.
func isNeverSilent(sourceFile *ast.SourceFile, name string) bool {
	return maintanalysis.SearchNodes(sourceFile.AsNode(), func(node *ast.Node) model.WalkStep {
		if ast.IsVariableDeclaration(node) && ast.IsVarConst(node) && assignedName(node.Name()) == name &&
			node.Initializer() != nil && node.Initializer().Kind == ast.KindFalseKeyword {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// givenValue is the target and value of a declaration, a default or an assignment. What a branch assigns
// (`if (args.v) options.verbose = true`) and what a call is given (`connect({ debug: true })`) say nothing about the
// switch as it stands.
func givenValue(node *ast.Node) (target, value *ast.Node) {
	switch {
	case ast.IsVariableDeclaration(node) || ast.IsParameterDeclaration(node) || ast.IsBindingElement(node) || ast.IsPropertyDeclaration(node):
		return node.Name(), node.Initializer()
	case ast.IsPropertyAssignment(node) && !ast.IsCallExpression(tsx.Parent(node.Parent)) && !ast.IsNewExpression(tsx.Parent(node.Parent)):
		return node.Name(), node.Initializer()
	case ast.IsAssignmentExpression(node, true) && tsx.FindAncestor(node, isBranch) == nil:
		return tsx.Unreparse(node.AsBinaryExpression().Left), node.AsBinaryExpression().Right
	}
	return nil, nil
}

func isBranch(node *ast.Node) bool {
	return ast.IsIfStatement(node) || ast.IsSwitchStatement(node)
}

func isTruthyLiteral(value *ast.Node) bool {
	value = unwrapParentheses(tsx.Unreparse(value))
	if ast.IsBinaryExpression(value) {
		operator := value.AsBinaryExpression().OperatorToken.Kind
		return (operator == ast.KindBarBarToken || operator == ast.KindQuestionQuestionToken) && isTruthyLiteral(value.AsBinaryExpression().Right)
	}
	return value.Kind == ast.KindTrueKeyword ||
		(ast.IsNumericLiteral(value) || ast.IsStringLiteralLike(value)) && !falseTexts.Has(value.Text())
}

// switchedOutputReason is the reason of the switch around a console call, or of a return before it.
func (switches consoleSwitchCache) switchedOutputReason(node *ast.Node) string {
	for child, parent := node, tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if reason := switches.reasonOfParent(parent, child); reason != "" {
			return reason
		}
	}
	return ""
}

func (switches consoleSwitchCache) reasonOfParent(parent, child *ast.Node) string {
	switch {
	case ast.IsIfStatement(parent) && child != tsx.Unreparse(parent.Expression()):
		return switches.switchReason(parent.Expression(), child == parent.AsIfStatement().ThenStatement)
	case ast.IsBinaryExpression(parent) && child == parent.AsBinaryExpression().Right &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken:
		return switches.switchReason(parent.AsBinaryExpression().Left, true)
	case ast.IsBlock(parent):
		return switches.reasonOfEarlierReturn(parent, child)
	}
	return ""
}

// reasonOfEarlierReturn: `if (!debug) return;` before the statement.
func (switches consoleSwitchCache) reasonOfEarlierReturn(block, before *ast.Node) string {
	for _, statement := range tsx.Statements(block) {
		if statement == before {
			return ""
		}
		if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
			continue
		}
		then := statement.AsIfStatement().ThenStatement
		if ast.IsBlock(then) && len(tsx.Statements(then)) == 1 {
			then = tsx.Statements(then)[0]
		}
		if !ast.IsReturnStatement(then) {
			continue
		}
		if reason := switches.switchReason(statement.Expression(), false); reason != "" {
			return reason
		}
	}
	return ""
}
