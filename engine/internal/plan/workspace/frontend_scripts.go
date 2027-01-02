package workspace

import (
	"bytes"
	"io"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// A plain script may hold JSX or React code under its .js name, which only its content tells. The limits keep that look
// cheap in a large repository without a frontend.
const (
	maximumProbedScripts = 400
	probedScriptBytes    = 32 * 1024
	// Opening a file waits far longer than reading it, so several are opened at once.
	scriptReaders = 16
)

var (
	plainScript          = regexp.MustCompile(`(?i)\.[cm]?js$`)
	angularComponentFile = regexp.MustCompile(`(?i)\.component\.ts$`)
	// Folders and names that usually hold the components of an application, read first.
	componentPath = regexp.MustCompile(`(?i)(?:^|/)(?:src|app|components?|screens?|pages|views)/|(?:^|/)(?:app|index)\.[cm]?js$`)
	reactModules  = map[string]bool{"react": true, "react-native": true}
	reactName     = regexp.MustCompile(`['"]react(?:-native)?['"]`)
)

// holdsComponents checks JSX files, plain scripts with React or JSX, and Angular components with inline templates.
func (p *planner) holdsComponents(root string, files []string) bool {
	return slices.ContainsFunc(files, frontendJSX.MatchString) || p.holdsComponentScripts(root, files)
}

// holdsComponentScripts reads each script once in a plan, however many packages and folders list it, and no more than
// the limit in all of them together.
func (p *planner) holdsComponentScripts(root string, files []string) bool {
	unread := []string{}
	for _, file := range probableComponents(files) {
		absolute := resolveFrom(root, file)
		component, isKnown := p.probedScripts[absolute]
		if component {
			return true
		}
		if !isKnown {
			unread = append(unread, absolute)
		}
	}
	unread = unread[:min(len(unread), max(maximumProbedScripts-len(p.probedScripts), 0))]
	for batch := range slices.Chunk(unread, scriptReaders) {
		if p.probeScripts(batch) {
			return true
		}
	}
	return false
}

// probeScripts reads the files at once, records what they hold and is whether one of them is a component.
func (p *planner) probeScripts(files []string) bool {
	found := make([]bool, len(files))
	var readers parallel.Group
	for index, file := range files {
		readers.Go(func() { found[index] = hasComponentCode(file, readHead(file)) })
	}
	readers.Wait()
	for index, file := range files {
		p.probedScripts[file] = found[index]
	}
	return slices.Contains(found, true)
}

// probableComponents limits TypeScript probes to Angular component filenames.
func probableComponents(files []string) []string {
	likely, others := []string{}, []string{}
	for _, file := range files {
		switch {
		case (!plainScript.MatchString(file) && !angularComponentFile.MatchString(file)) || sharedmisc.IsVendoredMinified(file):
		case componentPath.MatchString(strings.ReplaceAll(file, `\`, "/")):
			likely = append(likely, file)
		default:
			others = append(others, file)
		}
	}
	return append(likely, others...)
}

// readHead is the start of a file, or nothing when it cannot be read.
func readHead(file string) []byte {
	opened, err := observed.Open(file)
	if err != nil {
		return nil
	}
	defer opened.Close()
	content, err := io.ReadAll(io.LimitReader(opened, probedScriptBytes))
	if err != nil {
		return nil
	}
	return content
}

// hasComponentCode only parses likely frontend scripts so comments and strings alone do not count.
func hasComponentCode(file string, content []byte) bool {
	if angularComponentFile.MatchString(file) {
		return hasInlineAngularComponent(file, content)
	}
	if !(bytes.Contains(content, []byte("react")) && reactName.Match(content)) && !holdsElementStart(content) {
		return false
	}
	name := tspath.NormalizePath(file)
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}, string(content), core.ScriptKindJS)
	return isComponentNode(source.AsNode())
}

// A selected workspace may import Angular from its parent without listing it in its own manifest.
func hasInlineAngularComponent(file string, content []byte) bool {
	if !bytes.Contains(content, []byte("@angular/core")) || !bytes.Contains(content, []byte("template")) {
		return false
	}
	name := tspath.NormalizePath(file)
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}, string(content), core.ScriptKindTS)
	decorators := make(map[string]bool)
	for _, statement := range source.Statements.Nodes {
		recordAngularImports(statement, decorators)
	}
	return len(decorators) > 0 && slices.ContainsFunc(source.Statements.Nodes, func(statement *ast.Node) bool {
		return hasInlineTemplateDecorator(statement, decorators)
	})
}

func recordAngularImports(statement *ast.Node, decorators map[string]bool) {
	if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteralLike(statement.ModuleSpecifier()) || statement.ModuleSpecifier().Text() != "@angular/core" {
		return
	}
	clause := statement.ImportClause()
	if clause == nil || clause.IsTypeOnly() || clause.AsImportClause().NamedBindings == nil {
		return
	}
	bindings := clause.AsImportClause().NamedBindings
	if ast.IsNamespaceImport(bindings) {
		decorators[bindings.Name().Text()+".Component"] = true
		return
	}
	for _, item := range bindings.Elements() {
		if !item.IsTypeOnly() && item.PropertyNameOrName().Text() == "Component" {
			decorators[item.Name().Text()] = true
		}
	}
}

func hasInlineTemplateDecorator(statement *ast.Node, decorators map[string]bool) bool {
	if !ast.IsClassDeclaration(statement) {
		return false
	}
	for _, decorator := range statement.Decorators() {
		call := decorator.Expression()
		if !ast.IsCallExpression(call) || len(call.Arguments()) == 0 || !ast.IsObjectLiteralExpression(call.Arguments()[0]) {
			continue
		}
		callee := call.Expression()
		if ast.IsIdentifier(callee) {
			if !decorators[callee.Text()] {
				continue
			}
		} else if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(callee.Expression()) ||
			!decorators[callee.Expression().Text()+"."+callee.Name().Text()] {
			continue
		}
		for _, field := range call.Arguments()[0].Properties() {
			if ast.IsPropertyAssignment(field) && (ast.IsIdentifier(field.Name()) || ast.IsStringLiteral(field.Name())) && field.Name().Text() == "template" {
				return true
			}
		}
	}
	return false
}

// holdsElementStart is whether a "<" opens an element where an expression starts, which markup inside a string does
// not. A regular expression for this is far slower over many files.
func holdsElementStart(content []byte) bool {
	for offset := 0; ; offset++ {
		found := bytes.IndexByte(content[offset:], '<')
		if found < 0 {
			return false
		}
		offset += found
		if isElementName(content[offset+1:]) && startsExpression(content[:offset]) {
			return true
		}
	}
}

// isElementName is whether the text after "<" is a fragment's ">" or a name followed by an attribute or the tag's end.
// "<>" is also an operator in the grammars of syntax highlighters, so a fragment needs its closing tag.
func isElementName(after []byte) bool {
	length := 0
	for length < len(after) && isNameByte(after[length]) {
		length++
	}
	if length == len(after) {
		return false
	}
	if length == 0 {
		return after[0] == '>' && bytes.Contains(after, []byte("</>"))
	}
	return isLetter(after[0]) && bytes.IndexByte([]byte(" \t\r\n/>"), after[length]) >= 0
}

func isLetter(character byte) bool {
	return character|0x20 >= 'a' && character|0x20 <= 'z'
}

func isNameByte(character byte) bool {
	return isLetter(character) || character >= '0' && character <= '9' || bytes.IndexByte([]byte("_.:-"), character) >= 0
}

func startsExpression(before []byte) bool {
	before = bytes.TrimRight(before, " \t\r\n")
	if len(before) == 0 {
		return false
	}
	return bytes.IndexByte([]byte("(=?:&|[,"), before[len(before)-1]) >= 0 ||
		bytes.HasSuffix(before, []byte("=>")) || bytes.HasSuffix(before, []byte("return")) ||
		bytes.HasSuffix(before, []byte("default"))
}

func isComponentNode(node *ast.Node) bool {
	switch {
	case ast.IsJsxSelfClosingElement(node) || ast.IsJsxFragment(node) || isClosedElement(node):
		return true
	case ast.IsImportDeclaration(node):
		return isReactModule(node.ModuleSpecifier())
	case ast.IsRequireCall(node, true):
		return isReactModule(node.Arguments()[0])
	}
	return node.ForEachChild(isComponentNode)
}

// isClosedElement leaves out the type parameter of a Flow function, as in `<T>(value: T) => value`, which parses as an
// element that never closes.
func isClosedElement(node *ast.Node) bool {
	if !ast.IsJsxElement(node) {
		return false
	}
	element := node.AsJsxElement()
	return ast.TagNamesAreEquivalent(element.OpeningElement.TagName(), element.ClosingElement.TagName())
}

func isReactModule(specifier *ast.Node) bool {
	return ast.IsStringLiteralLike(specifier) && reactModules[specifier.Text()]
}
