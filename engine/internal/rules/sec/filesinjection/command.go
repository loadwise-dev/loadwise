// Port of lib/security/injection/command.ts.
// `command-injection`: a value reaches a command line that a shell parses. `exec` always uses a
// shell; `spawn`,
// `execFile`, execa and cross-spawn only with a `shell` option or an explicit `sh -c`. Argument
// injection into a fixed executable is out of scope. The execa and zx `$` templates are in
// command-template.ts.
package filesinjection

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/injection"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/seccore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// commandRuleId is ruleId of command.ts.
const commandRuleId = "command-injection"

// requestSelectedExecutableRuleId is the id reportExecutable reports.
const requestSelectedExecutableRuleId = "request-selected-executable"

const untracedReason = "The interpolated value is a parameter with no traced caller; confirm no caller passes request data."

var shellCommands = map[string]bool{"exec": true, "execSync": true}
var spawnCommands = map[string]bool{"spawn": true, "spawnSync": true, "execFile": true, "execFileSync": true}
var execaCommands = map[string]bool{"execaCommand": true, "execaCommandSync": true, "command": true, "commandSync": true}
var execaSpawns = map[string]bool{"execa": true, "execaSync": true, "default": true, "sync": true}

// cross-spawn 7 exports `spawn` itself (`default`, or `*` when required) with `.spawn` and `.sync`; 8
// exports `spawn` and `spawnSync`.
var crossSpawns = map[string]bool{"default": true, "*": true, "spawn": true, "sync": true, "spawnSync": true}
var spawnMethods = unionOf(spawnCommands, execaSpawns, crossSpawns)
var allCommandMethods = unionOf(shellCommands, execaCommands, spawnMethods)

var posixShells = jsre.MustCompile(`^(?:(?:\/usr)?\/bin\/)?(?:sh|bash|zsh|dash|ksh)$`, "i")
var cmdShells = jsre.MustCompile(`^cmd(?:\.exe)?$`, "i")
var powerShells = jsre.MustCompile(`^(?:powershell|pwsh)(?:\.exe)?$`, "i")
var posixShortFlags = jsre.MustCompile(`^-[a-z]+$`, "i")
var cmdFlag = jsre.MustCompile(`^\/[ck]$`, "i")

// PowerShell matches its switches case-insensitively and by prefix: `-c`, `-Com`, `-COMMAND`.
var powerShellFlag = jsre.MustCompile(`^(?:--?|\/)c(?:o(?:m(?:m(?:a(?:n(?:d)?)?)?)?)?)?$`, "i")
var powerShellEncodedFlag = jsre.MustCompile(`^-(?:e|ec|enc|encodedcommand)$`, "i")

// unionOf is `new Set([...first, ...second])`, for the membership tests these sets serve.
func unionOf(sets ...map[string]bool) map[string]bool {
	union := map[string]bool{}
	for _, set := range sets {
		for name := range set {
			union[name] = true
		}
	}
	return union
}

// How `program` takes a script: the flag before it, and whether the script is only the next
// argument (POSIX shells pass the rest as `$0`, `$1`, ...) or the rest of the command line (cmd and
// PowerShell join every later argument into the command).
type shellProgramInfo struct {
	isFlag    func(text string) bool
	takesRest bool
}

// shellProgram returns nil where the TypeScript returns undefined.
func shellProgram(program string) *shellProgramInfo {
	// program.split(/[\\/]/).at(-1) ?? program
	program = program[strings.LastIndexAny(program, "\\/")+1:]
	if posixShells.Test(program) {
		return &shellProgramInfo{isFlag: func(text string) bool { return strings.Contains(text, "c") && posixShortFlags.Test(text) }, takesRest: false}
	}
	if cmdShells.Test(program) {
		return &shellProgramInfo{isFlag: func(text string) bool { return cmdFlag.Test(text) }, takesRest: true}
	}
	if powerShells.Test(program) {
		return &shellProgramInfo{
			isFlag:    func(text string) bool { return powerShellFlag.Test(text) || powerShellEncodedFlag.Test(text) },
			takesRest: true,
		}
	}
	return nil
}

func commandMessage(label string) string {
	return "`" + label + "` reaches a shell command line, so shell metacharacters in it run as commands. Call `execFile`/`spawn` without `shell` and pass the value as an array element."
}

// `exec`, or the function `promisify(exec)` returned, as the child_process export name. "" stands for
// undefined: an export name is never empty.
func childProcessExport(call *ast.Node, context *model.SecurityRuleContext) string {
	library := context.LibraryCall(call)
	if libraryModuleIs(library, "child_process") {
		return injection.CalledExport(library)
	}
	callee := skipOuterExpressions(expressionOf(call))
	if !ast.IsIdentifier(callee) {
		return ""
	}
	initializer := injection.InitializerOf(callee, context.Checker)
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return ""
	}
	wrapper := context.LibraryCall(initializer)
	if !libraryModuleIs(wrapper, "util") || injection.CalledExport(wrapper) != "promisify" {
		return ""
	}
	wrapped := skipOuterExpressions(at(argumentsOf(initializer), 0))
	if wrapped == nil {
		return ""
	}
	if ast.IsIdentifier(wrapped) {
		binding := securitybindings.ImportedFrom(wrapped, context.Checker)
		if binding != nil && binding.Module == "child_process" && binding.Exported != nil {
			return *binding.Exported
		}
		return ""
	}
	if ast.IsPropertyAccessExpression(wrapped) && ast.IsIdentifier(expressionOf(wrapped)) {
		// { ...importedFrom(wrapped.expression, checker), exported: wrapped.name.text }
		binding := securitybindings.ImportedFrom(expressionOf(wrapped), context.Checker)
		if binding != nil && binding.Module == "child_process" {
			return wrapped.Name().Text()
		}
	}
	return ""
}

// An options object written inline or held in a `const`, also behind `const options = base`.
func objectLiteralOf(expression *ast.Node, context *model.SecurityRuleContext, visited map[*ast.Node]bool) *ast.Node {
	value := skipOuterExpressions(expression)
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	if !ast.IsIdentifier(value) || visited[value] {
		return nil
	}
	visited[value] = true
	initializer := injection.InitializerOf(value, context.Checker)
	if initializer == nil {
		return nil
	}
	return objectLiteralOf(initializer, context, visited)
}

func optionsOf(args []*ast.Node, context *model.SecurityRuleContext) *ast.Node {
	for index := len(args) - 1; index >= 1; index-- {
		if objectLiteralOf(args[index], context, map[*ast.Node]bool{}) != nil {
			return args[index]
		}
	}
	return nil
}

func isShellValue(expression *ast.Node, context *model.SecurityRuleContext) bool {
	value := skipOuterExpressions(expression)
	seen := map[*ast.Node]bool{}
	for ast.IsIdentifier(value) {
		initializer := injection.InitializerOf(value, context.Checker)
		if initializer == nil || seen[initializer] {
			return false
		}
		seen[initializer] = true
		value = initializer
	}
	return value.Kind == ast.KindTrueKeyword || (ast.IsStringLiteralLike(value) && len(value.Text()) > 0)
}

// shellSettingValue is `boolean | undefined`: the `shell` setting of an options value.
type shellSettingValue int

const (
	shellSettingUndefined shellSettingValue = iota
	shellSettingFalse
	shellSettingTrue
)

func shellSettingOf(value bool) shellSettingValue {
	if value {
		return shellSettingTrue
	}
	return shellSettingFalse
}

// The `shell` setting of an options value: true for `{ shell: true }` or `{ shell: '/bin/bash' }`,
// false when set to anything else, undefined when the options do not set it. A later property,
// spread or `options.shell = ...` write overrides an earlier one. A write after `before` (the
// analyzed call, or the spread that copies the value) is ignored when it runs in the same function,
// and disables the setting when it sits in another function, since source order is not execution
// order there. A write to an unresolved name may have set `shell`, so it disables the setting too. `resolving` holds the values on the current path, so a cycle stops without
// hiding a value spread twice.
func enclosingFunction(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool { return ast.IsFunctionLike(ancestor) || ast.IsSourceFile(ancestor) })
}

func shellSetting(expression *ast.Node, context *model.SecurityRuleContext, resolving map[*ast.Node]bool, before *ast.Node) shellSettingValue {
	value := skipOuterExpressions(expression)
	if resolving[value] {
		return shellSettingFalse
	}
	resolving[value] = true
	defer delete(resolving, value)
	if ast.IsObjectLiteralExpression(value) {
		return literalShellSetting(value, context, resolving)
	}
	if !ast.IsIdentifier(value) {
		return shellSettingFalse
	}
	initializer := injection.InitializerOf(value, context.Checker)
	setting := shellSettingFalse
	if initializer != nil {
		setting = shellSetting(initializer, context, resolving, before)
	}
	for _, write := range injection.FieldWritesOf(value, context.Checker) {
		assignment := write.Assignment.AsBinaryExpression()
		if context.Start(write.Assignment) >= context.Start(before) {
			if enclosingFunction(write.Assignment) != enclosingFunction(before) {
				setting = shellSettingFalse
			}
			continue
		}
		if write.Name == "shell" {
			setting = shellSettingOf(assignment.OperatorToken.Kind == ast.KindEqualsToken && isShellValue(assignment.Right, context))
		} else if write.Name == "" {
			// A computed key (name is undefined in the TypeScript).
			setting = shellSettingFalse
		}
	}
	return setting
}

func literalShellSetting(options *ast.Node, context *model.SecurityRuleContext, resolving map[*ast.Node]bool) shellSettingValue {
	setting := shellSettingUndefined
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) {
			if spread := shellSetting(property.Expression(), context, resolving, property); spread != shellSettingUndefined {
				setting = spread
			}
			continue
		}
		name, found := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !found || name == "shell" {
			var value *ast.Node
			if ast.IsPropertyAssignment(property) {
				value = initializerOfDeclaration(property)
			} else if ast.IsShorthandPropertyAssignment(property) {
				value = property.Name()
			}
			setting = shellSettingOf(found && name == "shell" && value != nil && isShellValue(value, context))
		}
	}
	return setting
}

func shellEnabled(options *ast.Node, context *model.SecurityRuleContext) bool {
	return shellSetting(options, context, map[*ast.Node]bool{}, options) == shellSettingTrue
}

func usesShell(args []*ast.Node, context *model.SecurityRuleContext) bool {
	options := optionsOf(args, context)
	return options != nil && shellEnabled(options, context)
}

func argumentList(args []*ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := skipOuterExpressions(at(args, 1))
	list := value
	if value != nil && ast.IsIdentifier(value) {
		list = injection.InitializerOf(value, context.Checker)
	}
	if list != nil && ast.IsArrayLiteralExpression(list) {
		return list
	}
	return nil
}

// The script of `spawn('sh', ['-c', script])`, or every argument after `cmd /c`.
func shellScript(args []*ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	program := skipOuterExpressions(at(args, 0))
	var shell *shellProgramInfo
	if program != nil && ast.IsStringLiteralLike(program) {
		shell = shellProgram(program.Text())
	}
	var list *ast.Node
	if shell != nil {
		list = argumentList(args, context)
	}
	if shell == nil || list == nil {
		return []*ast.Node{}
	}
	elements := elementsOf(list)
	flag := -1
	for index, element := range elements {
		if ast.IsStringLiteralLike(element) && shell.isFlag(element.Text()) {
			flag = index
			break
		}
	}
	if flag < 0 {
		return []*ast.Node{}
	}
	if shell.takesRest {
		return elements[flag+1:]
	}
	return []*ast.Node{at(elements, flag+1)}
}

// `const spawn = require('cross-spawn').spawn`, which the import tier does not follow.
func requiredMember(call *ast.Node, context *model.SecurityRuleContext) *model.LibraryCall {
	callee := skipOuterExpressions(expressionOf(call))
	var initializer *ast.Node
	if ast.IsIdentifier(callee) {
		initializer = injection.InitializerOf(callee, context.Checker)
	}
	if initializer == nil || !ast.IsPropertyAccessExpression(initializer) {
		return nil
	}
	owner := skipOuterExpressions(expressionOf(initializer))
	if !securitybindings.IsRequireCall(owner) {
		return nil
	}
	return &model.LibraryCall{
		Module:   stringPointer(securitybindings.ModuleName(tsx.Arguments(owner)[0].Text())),
		Exported: stringPointer(initializer.Name().Text()),
		Method:   nil,
		Tier:     model.LibraryCallTierImport,
	}
}

func isSpawn(module string, name string) bool {
	return (module == "child_process" && spawnCommands[name]) ||
		(module == "execa" && execaSpawns[name]) ||
		(module == "cross-spawn" && crossSpawns[name])
}

// The expressions a shell parses for this call.
func shellInputs(call *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	arguments := argumentsOf(call)
	if len(arguments) == 0 {
		return []*ast.Node{}
	}
	callee := skipOuterExpressions(expressionOf(call))
	if ast.IsPropertyAccessExpression(callee) && !allCommandMethods[callee.Name().Text()] {
		return []*ast.Node{}
	}
	exported := childProcessExport(call, context)
	var library *model.LibraryCall
	if exported == "" {
		library = context.LibraryCall(call)
		if library == nil {
			library = requiredMember(call, context)
		}
	}
	name := exported
	if name == "" {
		name = injection.CalledExport(library)
	}
	module := libraryModule(library)
	if exported != "" {
		module = "child_process"
	}
	// `exec(...['echo fixed', options])` runs only the first element.
	args := injection.PositionalArguments(arguments)
	if module == "shelljs" && name == "exec" {
		return []*ast.Node{at(args, 0)}
	}
	if name == "" {
		return []*ast.Node{}
	}
	if module == "execa" && execaCommands[name] {
		return []*ast.Node{at(args, 0)}
	}
	if module == "child_process" && shellCommands[name] {
		return []*ast.Node{at(args, 0)}
	}
	if !isSpawn(module, name) {
		return []*ast.Node{}
	}
	if usesShell(args, context) {
		list := argumentList(args, context)
		inputs := []*ast.Node{at(args, 0)}
		if list != nil {
			return append(inputs, elementsOf(list)...)
		}
		return append(inputs, at(args, 1))
	}
	return shellScript(args, context)
}

// An interpolated part that is a parameter no traced caller reaches.
func untracedPart(input *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := skipOuterExpressions(input)
	assembled := ast.IsTemplateExpression(value) ||
		(ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken)
	if !assembled {
		return nil
	}
	for _, part := range seccore.OperandsOf(value) {
		if requestnode.AnalyzeFragment(part, context.Checker) == nil && context.Taint.IsUntracedParameter(part) {
			return part
		}
	}
	return nil
}

func hasDefaultShellArgument(argument *ast.Node) bool {
	value := skipOuterExpressions(argument)
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return true
	}
	if ast.IsArrayLiteralExpression(value) {
		return len(value.Elements()) == 0
	}
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, property := range value.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		name, found := coresyntaxast.StaticPropertyName(property.Name(), nil)
		initializer := skipOuterExpressions(initializerOfDeclaration(property))
		if !((found && name == "shell" && initializer.Kind == ast.KindTrueKeyword) ||
			(found && name == "stdio" && ast.IsStringLiteralLike(initializer))) {
			return false
		}
	}
	return true
}

// Reports `input` when request data or an untraced parameter reaches it; `isGuarded` can excuse a traced value
// (nil stands for the default `() => false`).
func reportShellInput(input *ast.Node, context *model.SecurityRuleContext, isGuarded func() bool) {
	trace := context.Taint.Trace(input, model.SinkKindShell, nil)
	if trace != nil {
		if isGuarded == nil || !isGuarded() {
			injection.ReportTraced(context, input, commandRuleId, commandMessage(trace.Label), trace, nil)
		}
		return
	}
	parameter := untracedPart(input, context)
	if parameter != nil {
		context.Report(input, commandRuleId, commandMessage(context.NodeText(parameter)), untracedReason, nil)
	}
}

// CommandCheck is check of command.ts (Namespace.check; node is a CallExpression).
func CommandCheck(call *ast.Node, context *model.SecurityRuleContext) {
	for _, argument := range shellInputs(call, context) {
		// `exec(...[command])` runs whatever the spread supplies.
		input := argument
		if argument != nil && ast.IsSpreadElement(argument) {
			input = expressionOf(argument)
		}
		if input == nil {
			continue
		}
		reportShellInput(input, context, func() bool {
			arguments := argumentsOf(call)
			if at(arguments, 0) != input || !isGuardedOutputToken(input, call, context.Checker) || childProcessExport(call, context) == "" {
				return false
			}
			for _, rest := range arguments[1:] {
				if !hasDefaultShellArgument(rest) {
					return false
				}
			}
			return true
		})
	}
}

// CommandCheckExecutable is checkExecutable of command.ts (Namespace.checkExecutable; node is a CallExpression).
func CommandCheckExecutable(call *ast.Node, context *model.SecurityRuleContext) {
	callee := skipOuterExpressions(expressionOf(call))
	if ast.IsPropertyAccessExpression(callee) && !spawnMethods[callee.Name().Text()] {
		return
	}
	exported := childProcessExport(call, context)
	var binding *model.LibraryCall
	if exported == "" {
		binding = context.LibraryCall(call)
	}
	name := exported
	if name == "" {
		name = injection.CalledExport(binding)
	}
	module := libraryModule(binding)
	if exported != "" {
		module = "child_process"
	}
	if name == "" || !isSpawn(module, name) {
		return
	}
	args := injection.PositionalArguments(argumentsOf(call))
	first := at(args, 0)
	if first == nil || ast.IsSpreadElement(first) || usesShell(args, context) {
		return
	}

	reportExecutable(first, context)
}

func reportExecutable(first *ast.Node, context *model.SecurityRuleContext) {
	trace := context.Taint.Trace(first, model.SinkKindExecutable, nil)
	if trace == nil {
		return
	}
	injection.ReportTraced(
		context,
		first,
		requestSelectedExecutableRuleId,
		"Request data selects the executable for a process launch. Resolve external choices to an explicit mapping of approved executables.",
		trace,
		stringPointer("Review the executable selection boundary and any approved mapping not visible at this call."),
	)
}
