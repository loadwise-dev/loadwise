package filesindex

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesci"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const templateRawHtmlRuleId = "template-raw-html-binding"

// ComponentMarkupResult is the `{ findings, skipReason? }` result of checkComponentMarkup.
type ComponentMarkupResult struct {
	Findings []model.FileFinding
	// SkipReason is "" when undefined.
	SkipReason string
}

// createTypeScriptSource is `ts.createSourceFile(name, text, ts.ScriptTarget.Latest, true)`; typescript-go wants an
// absolute, normalized name, which reaches no output here.
func createTypeScriptSource(fileName string, text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, text, core.ScriptKindTS)
}

func provenSanitizers(scripts []string) *jskit.Set[string] {
	imported := jskit.NewSet[string]()
	for _, source := range scripts {
		script := createTypeScriptSource("/component.ts", source)
		for _, statement := range script.Statements.Nodes {
			if !ast.IsImportDeclaration(statement) {
				continue
			}
			declaration := statement.AsImportDeclaration()
			if !ast.IsStringLiteral(declaration.ModuleSpecifier) {
				continue
			}
			clause := declaration.ImportClause
			if clause == nil || clause.IsTypeOnly() {
				continue
			}
			module := declaration.ModuleSpecifier.Text()
			if module != "dompurify" && module != "isomorphic-dompurify" {
				continue
			}
			if name := clause.AsImportClause().Name(); name != nil {
				imported.Add(name.Text())
			}
			if bindings := clause.AsImportClause().NamedBindings; bindings != nil && ast.IsNamespaceImport(bindings) {
				imported.Add(bindings.Name().Text())
			}
		}
	}
	return imported
}

func isVisibleSanitizer(name string, sanitizers *jskit.Set[string], scopes []*jskit.Set[string]) bool {
	if !sanitizers.Has(name) {
		return false
	}
	for _, names := range scopes {
		if names.Has(name) || names.Has(template.UnknownVueBinding) {
			return false
		}
	}
	return true
}

func isKnownSafe(binding template.RawHtmlBinding, sanitizers *jskit.Set[string]) bool {
	if binding.Expression == nil {
		return false
	}
	parsed := createTypeScriptSource("/binding.ts", "const value = ("+*binding.Expression+");")
	if len(parsed.Diagnostics()) > 0 {
		return false
	}
	statements := parsed.Statements.Nodes
	if len(statements) != 1 || !ast.IsVariableStatement(statements[0]) {
		return false
	}
	declarations := statements[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) == 0 || declarations[0].Initializer() == nil {
		return false
	}
	value := ast.SkipOuterExpressions(declarations[0].Initializer(), ast.OEKAll)
	if ast.IsStringLiteralLike(value) {
		return true
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	call := value.AsCallExpression()
	if len(call.Arguments.Nodes) != 1 || !ast.IsPropertyAccessExpression(call.Expression) {
		return false
	}
	access := call.Expression.AsPropertyAccessExpression()
	return access.Name().Text() == "sanitize" &&
		ast.IsIdentifier(access.Expression) &&
		isVisibleSanitizer(access.Expression.Text(), sanitizers, binding.Scopes)
}

func init() {
	rule.RegisterDirect(rule.Direct{Entry: "checkComponentMarkup", Checker: "sec", Unit: filesIndexUnit, Run: replayCheckComponentMarkup})
}

// replayCheckComponentMarkup passes the target's replay path: the checks read only its extension and vendored or
// minified name markers, which the replay root does not add.
func replayCheckComponentMarkup(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, err := DirectTargetText(call)
	if err != nil {
		return nil, err
	}
	file := call.Target
	if call.ReportedAs != "" {
		file = call.ReportedAs
	}
	return CheckComponentMarkup(file, text).Findings, nil
}

func CheckComponentMarkup(file string, text string) ComponentMarkupResult {
	if filesci.IsServerTemplateFile(file) {
		return ComponentMarkupResult{Findings: filesci.CheckServerTemplateMarkup(templateRawHtmlRuleId, file, text)}
	}
	// A component without a raw HTML token has nothing to review, so an unsupported template preprocessor in it is not
	// a coverage gap.
	if !coreautofocustemplate.HasRawHtmlToken(file, text) {
		return ComponentMarkupResult{Findings: []model.FileFinding{}}
	}
	read := coreautofocustemplate.ReadComponentBindings(file, text)
	sanitizers := provenSanitizers(read.Scripts)
	findings := []model.FileFinding{}
	for _, binding := range read.Bindings {
		if isKnownSafe(binding, sanitizers) {
			continue
		}
		findings = append(findings, rule.EmptyFinding().
			Set("ruleId", templateRawHtmlRuleId).Set("line", binding.Line).Set("column", binding.Column).
			Set("message", "This template binding renders HTML directly. Review the value source and sanitization before rendering it.").
			Set("contextualReason", "The trust or sanitization of the value could not be established from this component."))
	}
	return ComponentMarkupResult{Findings: findings, SkipReason: read.SkipReason}
}
