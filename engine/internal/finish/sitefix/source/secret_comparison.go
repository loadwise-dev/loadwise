package source

// Port of security/site-fixes/secret-comparison.ts (secret-compared-non-constant-time).

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const secretComparisonNote = "Compares equal-length UTF-16 buffers while retaining JavaScript string equality and evaluating each operand once."

var (
	comparisonOperandNames = map[string]bool{"leftValue": true, "rightValue": true, "leftBytes": true, "rightBytes": true}
	commentStart           = regexp.MustCompile(`/[/*]`)
	typeScriptFile         = regexp.MustCompile(`(?i)\.[cm]?tsx?$`)
)

type importRequest struct{ module, exported, preferredName string }

// importBinding is the local name a request resolves to, and the import statement to add when none exists yet.
type importBinding struct {
	name      string
	statement string
}

func moduleText(declaration *ast.Node) string {
	return declaration.AsImportDeclaration().ModuleSpecifier.Text()
}

func importedBinding(request importRequest, imports []*ast.Node, names map[string]bool, declarations map[string]int) importBinding {
	for _, entry := range imports {
		if moduleText(entry) != request.module {
			continue
		}
		clause := entry.AsImportDeclaration().ImportClause
		if clause == nil {
			continue
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings == nil || bindings.Kind != ast.KindNamedImports {
			continue
		}
		for _, element := range bindings.AsNamedImports().Elements.Nodes {
			specifier := element.AsImportSpecifier()
			name := element.Name().Text()
			exported := element.Name()
			if specifier.PropertyName != nil {
				exported = specifier.PropertyName
			}
			if specifier.IsTypeOnly || exported.Text() != request.exported || comparisonOperandNames[name] {
				continue
			}
			if declarations[name] == 1 {
				return importBinding{name: name}
			}
		}
	}
	name := request.preferredName
	for suffix := 2; names[name]; suffix++ {
		name = request.preferredName + strconv.Itoa(suffix)
	}
	return importBinding{name: name, statement: "import { " + request.exported + " as " + name + " } from '" + request.module + "';"}
}

func isValueImport(statement *ast.Node) bool {
	if statement.Kind != ast.KindImportDeclaration || statement.AsImportDeclaration().ModuleSpecifier.Kind != ast.KindStringLiteral {
		return false
	}
	clause := statement.AsImportDeclaration().ImportClause
	if clause == nil {
		return true
	}
	if clause.AsImportClause().PhaseModifier == ast.KindTypeKeyword {
		return false
	}
	if clause.Name() != nil {
		return true
	}
	bindings := clause.AsImportClause().NamedBindings
	if bindings == nil {
		return false
	}
	if bindings.Kind != ast.KindNamedImports {
		return true
	}
	for _, element := range bindings.AsNamedImports().Elements.Nodes {
		if !element.AsImportSpecifier().IsTypeOnly {
			return true
		}
	}
	return false
}

type comparisonImports struct {
	buffer, compare importBinding
	lastImport      *ast.Node
}

func comparisonBindings(source *ast.SourceFile) *comparisonImports {
	var imports []*ast.Node
	for _, statement := range tsx.Statements(source.AsNode()) {
		if isValueImport(statement) {
			imports = append(imports, statement)
		}
	}
	// A value import of a Node host module is evidence that adding a Node crypto import fits this source file.
	hostModule := false
	for _, entry := range imports {
		if module := moduleText(entry); strings.HasPrefix(module, "node:") || module == "crypto" {
			hostModule = true
			break
		}
	}
	if !hostModule {
		return nil
	}
	names := map[string]bool{}
	declarations := map[string]int{}
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if node.Kind == ast.KindIdentifier {
			names[node.Text()] = true
			if ast.IsDeclarationName(node) {
				declarations[node.Text()]++
			}
		}
	})
	return &comparisonImports{
		buffer:     importedBinding(importRequest{"node:buffer", "Buffer", "loadwiseComparisonBuffer"}, imports, names, declarations),
		compare:    importedBinding(importRequest{"node:crypto", "timingSafeEqual", "loadwiseTimingSafeEqual"}, imports, names, declarations),
		lastImport: imports[len(imports)-1],
	}
}

var importLineRest = regexp.MustCompile(`^\s*(?://[^\r\n]*)?$`)

func importEdit(input sitefix.Input, position int, comparison *ast.Node, statements []string) (sitefix.Edit, bool) {
	text := input.File.Text
	end := len(text)
	if newline := strings.IndexByte(text[position:], '\n'); newline >= 0 {
		end = position + newline
		if end > 0 && text[end-1] == '\r' {
			end--
		}
	}
	// Leave other statements and multiline trailing comments on the import line alone.
	if !matchesJS(importLineRest, text[position:end]) {
		return sitefix.Edit{}, false
	}
	if tsx.ECMALine(input.File.Source, end) == tsx.ECMALine(input.File.Source, start(input, comparison)) {
		return sitefix.Edit{}, false
	}
	return sitefix.Edit{Start: end, End: end, NewText: "\n" + strings.Join(statements, "\n")}, true
}

// matchesJS tests a pattern whose \s must be JavaScript's: the whitespace Go's \s lacks (\v and Unicode spaces) is folded to a plain space first.
func matchesJS(pattern *regexp.Regexp, text string) bool {
	return pattern.MatchString(strings.Map(func(character rune) rune {
		if jskit.IsWhitespace(character) && !strings.ContainsRune("\t\n\f\r ", character) {
			return ' '
		}
		return character
	}, text))
}

// ComparisonProof returns the comparison text the secret-comparison checker proved safe to rewrite: the JavaScript
// finding's timingSafeStringComparison symbol property. Findings that come from the Go engine never carry it.
type ComparisonProof func(finding *jsv.Object) (string, bool)

func secretComparisonFix(proofOf ComparisonProof) sitefix.Builder {
	return func(input sitefix.Input) *sitefix.Result {
		if proofOf == nil {
			return nil
		}
		proof, ok := proofOf(input.Finding)
		if !ok || proof == "" || input.Node == nil || input.File == nil || input.File.Source == nil {
			return nil
		}
		text := input.File.Text
		comparison := ancestor(input.Node, func(candidate *ast.Node) bool {
			return candidate.Kind == ast.KindBinaryExpression && textOf(input, candidate) == proof
		})
		if comparison == nil {
			return nil
		}
		binary := comparison.AsBinaryExpression()
		if commentStart.MatchString(text[binary.Left.End():start(input, binary.Right)]) {
			return nil
		}
		bindings := comparisonBindings(input.File.Source)
		if bindings == nil {
			return nil
		}
		comparisonStart := start(input, comparison)
		indentation := indentationAt(text, comparisonStart)
		negation := ""
		if binary.OperatorToken.Kind == ast.KindExclamationEqualsEqualsToken {
			negation = "!"
		}
		typedParams := "(leftValue, rightValue)"
		if typeScriptFile.MatchString(input.File.Source.FileName()) {
			typedParams = "(leftValue: unknown, rightValue: unknown)"
		}
		replacement := strings.Join([]string{
			negation + "(" + typedParams + " => {",
			indentation + "  if (typeof leftValue !== 'string' || typeof rightValue !== 'string') return leftValue === rightValue;",
			indentation + "  const leftBytes = " + bindings.buffer.name + ".from(leftValue, 'utf16le');",
			indentation + "  const rightBytes = " + bindings.buffer.name + ".from(rightValue, 'utf16le');",
			indentation + "  return leftBytes.length === rightBytes.length && " + bindings.compare.name + "(leftBytes, rightBytes);",
			indentation + "})(" + textOf(input, binary.Left) + ", " + textOf(input, binary.Right) + ")",
		}, "\n")
		edits := []sitefix.Edit{{Start: comparisonStart, End: comparison.End(), NewText: replacement}}
		var imports []string
		for _, statement := range []string{bindings.buffer.statement, bindings.compare.statement} {
			if statement != "" {
				imports = append(imports, statement)
			}
		}
		if len(imports) > 0 {
			insertion, ok := importEdit(input, bindings.lastImport.End(), comparison, imports)
			if !ok {
				return nil
			}
			edits = append(edits, insertion)
		}
		return &sitefix.Result{Edits: edits, SeparateEdits: true, Note: secretComparisonNote}
	}
}
