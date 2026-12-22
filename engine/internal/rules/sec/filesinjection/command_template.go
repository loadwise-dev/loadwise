// `command-injection` for the execa and zx `$` templates. Both pass each interpolated value as one
// quoted argument, so a value only reaches a shell parser as the script after `sh -c`
// (“ $`sh -c ${script}` “), or, in execa, once the `shell` option joins the arguments into one
// command line.
package filesinjection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var execaTags = map[string]bool{"$": true, "execa": true, "execaSync": true}
var zxModules = map[string]bool{"zx": true, "zx/core": true}

const maxAliasDepth = 8

var whitespaceRun = jsre.MustCompile(`\s+`, "")

// `library` runs the template; `options` are the objects bound with `$(options)`.
type runnerShape struct {
	library string
	options []*ast.Node
}

// tokenPart is one element of `parts: (string | Expression)[]`: the literal text, or the interpolated expression.
type tokenPart struct {
	text       string
	expression *ast.Node
}

func (part tokenPart) isText() bool { return part.expression == nil }

// One argument of the command: its literal text, the values interpolated into it, and both in order.
type tokenShape struct {
	text   string
	values []*ast.Node
	parts  []tokenPart
}

// runnerFor returns nil where the TypeScript returns undefined; exported is nil when undefined.
func runnerFor(module string, exported *string) *runnerShape {
	if module == "execa" && exported != nil && execaTags[*exported] {
		return &runnerShape{library: "execa", options: []*ast.Node{}}
	}
	if zxModules[module] && exported != nil && *exported == "$" {
		return &runnerShape{library: "zx", options: []*ast.Node{}}
	}
	return nil
}

// The module a namespace expression stands for: `zx` from `import * as zx`, or `require('execa')`. ok is false
// where the TypeScript returns undefined.
func namespaceModule(expression *ast.Node, context *model.SecurityRuleContext) (string, bool) {
	node := skipOuterExpressions(expression)
	if securitybindings.IsRequireCall(node) {
		return securitybindings.ModuleName(tsx.Arguments(node)[0].Text()), true
	}
	var owner *model.ModuleBinding
	if ast.IsIdentifier(node) {
		owner = securitybindings.ImportedFrom(node, context.Checker)
	}
	if owner != nil && bindingExportedIs(owner, "*") {
		return owner.Module, true
	}
	return "", false
}

// The library behind a tag: `$`, `execa`, `zx.$`, `$.sync`, `$(options)` or a `const` alias of one.
func runnerOf(tag *ast.Node, context *model.SecurityRuleContext, depth int) *runnerShape {
	node := skipOuterExpressions(tag)
	if depth > maxAliasDepth {
		return nil
	}
	if ast.IsCallExpression(node) {
		arguments := astkit.Arguments(node)
		var runner *runnerShape
		if len(arguments) == 1 {
			runner = runnerOf(expressionOf(node), context, depth+1)
		}
		if runner == nil {
			return nil
		}
		options := append(append([]*ast.Node{}, runner.options...), arguments[0])
		return &runnerShape{library: runner.library, options: options}
	}
	if ast.IsPropertyAccessExpression(node) {
		if node.Name().Text() == "sync" {
			return runnerOf(expressionOf(node), context, depth+1)
		}
		module, found := namespaceModule(expressionOf(node), context)
		if !found {
			return nil
		}
		return runnerFor(module, stringPointer(node.Name().Text()))
	}
	if !ast.IsIdentifier(node) {
		return nil
	}
	binding := securitybindings.ImportedFrom(node, context.Checker)
	if binding != nil {
		return runnerFor(binding.Module, binding.Exported)
	}
	alias := injection.InitializerOf(node, context.Checker)
	if alias != nil {
		return runnerOf(alias, context, depth+1)
	}
	return nil
}

// The arguments the template splits into at whitespace; a value next to text joins its argument, and
// each element of an interpolated array literal is an argument of its own.
func templateTokens(template *ast.Node) []*tokenShape {
	tokens := []*tokenShape{}
	var current *tokenShape
	startToken := func() *tokenShape {
		token := &tokenShape{values: []*ast.Node{}}
		tokens = append(tokens, token)
		return token
	}
	addText := func(text string) {
		for index, chunk := range whitespaceRun.Split(text) {
			if index > 0 {
				current = nil
			}
			if chunk == "" {
				continue
			}
			if current == nil {
				current = startToken()
			}
			current.text += chunk
			current.parts = append(current.parts, tokenPart{text: chunk})
		}
	}
	addValue := func(expression *ast.Node) {
		value := skipOuterExpressions(expression)
		elements := []*ast.Node{expression}
		if ast.IsArrayLiteralExpression(value) {
			elements = elementsOf(value)
		}
		for index, element := range elements {
			if index > 0 {
				current = nil
			}
			if current == nil {
				current = startToken()
			}
			item := element
			if ast.IsSpreadElement(element) {
				item = expressionOf(element)
			}
			current.values = append(current.values, item)
			current.parts = append(current.parts, tokenPart{expression: item})
		}
	}
	if ast.IsNoSubstitutionTemplateLiteral(template) {
		addText(template.Text())
		return tokens
	}
	expression := template.AsTemplateExpression()
	addText(expression.Head.Text())
	for _, span := range expression.TemplateSpans.Nodes {
		addValue(tsx.Unreparse(span.AsTemplateSpan().Expression))
		addText(span.AsTemplateSpan().Literal.Text())
	}
	return tokens
}

// closesQuote reports whether an unescaped quote follows from offset.
func closesQuote(text string, offset int, quote byte) bool {
	// Indexing by byte: a backslash or quote is ASCII, and the byte skipped after a backslash is at worst the first of
	// a multi-byte character, whose other bytes equal neither.
	for index := offset; index < len(text); index++ {
		if quote == '"' && text[index] == '\\' {
			index++
		} else if text[index] == quote {
			return true
		}
	}
	return false
}

// zx hands its literal text to a shell, so a script that opens with a quote runs to the matching
// unescaped quote, which can sit inside a token (`"echo done";`) or several tokens later.
func quotedScriptValues(tokens []*tokenShape) []*ast.Node {
	opening := tokens[0].parts[0]
	// opening[0] is the first UTF-16 unit; a quote is ASCII, so the first byte decides the same way.
	var quote byte
	if opening.isText() && len(opening.text) > 0 {
		quote = opening.text[0]
	}
	if quote != '"' && quote != '\'' {
		return tokens[0].values
	}
	values := []*ast.Node{}
	offset := 1
	for _, token := range tokens {
		for _, part := range token.parts {
			if !part.isText() {
				values = append(values, part.expression)
				continue
			}
			if closesQuote(part.text, offset, quote) {
				return values
			}
			offset = 0
		}
	}
	return values
}

// The values in the script of `sh -c script`, or in every argument after `cmd /c`.
func scriptValues(tokens []*tokenShape, quotedScripts bool) []*ast.Node {
	if len(tokens) == 0 {
		return []*ast.Node{}
	}
	program, rest := tokens[0], tokens[1:]
	var shell *shellProgramInfo
	if len(program.values) == 0 {
		shell = shellProgram(program.text)
	}
	if shell == nil {
		return []*ast.Node{}
	}
	flag := -1
	for index, token := range rest {
		if len(token.values) == 0 && shell.isFlag(token.text) {
			flag = index
			break
		}
	}
	start := flag + 2
	if flag < 0 || start >= len(tokens) {
		return []*ast.Node{}
	}
	if shell.takesRest {
		values := []*ast.Node{}
		for _, token := range tokens[start:] {
			values = append(values, token.values...)
		}
		return values
	}
	if quotedScripts {
		return quotedScriptValues(tokens[start:])
	}
	return tokens[start].values
}

// CommandTemplateCheckTemplate expects node to be a TaggedTemplateExpression.
func CommandTemplateCheckTemplate(node *ast.Node, context *model.SecurityRuleContext) {
	tagged := node.AsTaggedTemplateExpression()
	runner := runnerOf(tsx.Unreparse(tagged.Tag), context, 0)
	if runner == nil {
		return
	}
	tokens := templateTokens(tagged.Template)
	joined := false
	if runner.library == "execa" {
		for _, options := range runner.options {
			if shellEnabled(options, context) {
				joined = true
				break
			}
		}
	}
	if !joined && len(tokens) > 0 {
		for _, value := range tokens[0].values {
			reportExecutable(value, context)
		}
	}
	var inputs []*ast.Node
	if joined {
		for _, token := range tokens {
			inputs = append(inputs, token.values...)
		}
	} else {
		inputs = scriptValues(tokens, runner.library == "zx")
	}
	for _, input := range inputs {
		reportShellInput(input, context, nil)
	}
}
