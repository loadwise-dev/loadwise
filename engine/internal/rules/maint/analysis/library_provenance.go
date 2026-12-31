package analysis

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var embeddedEditorVersion = regexp.MustCompile(`^\(function\(global\) \{\s*// (\w+) version (\d+\.\d+)\s*//\s*// (\w+) is the only global var we claim\s*var (\w+) = \(function\(\) \{`)
var panelRevision = regexp.MustCompile(`\bREVISION: \d+,`)

// Only the inner release belongs to the editor. Its host can append local extensions.
func embeddedEditor(source *ast.SourceFile, header string) *ast.Node {
	version := embeddedEditorVersion.FindStringSubmatch(header)
	if version == nil || version[1] != version[3] || version[1] != version[4] || !singleScriptExpression(source) {
		return nil
	}
	call := source.Statements.Nodes[0].Expression()
	if !ast.IsCallExpression(call) {
		return nil
	}
	factory := ast.SkipParentheses(call.Expression())
	if !ast.IsFunctionExpression(factory) {
		return nil
	}
	statements := tsx.Statements(factory.Body())
	if len(statements) == 0 || !ast.IsVariableStatement(statements[0]) {
		return nil
	}
	text := tsx.Text(source, statements[0])
	tail := text[max(0, len(text)-generatedHeaderLength):]
	release := coreVersion.FindStringSubmatch(tail)
	if release != nil && release[1] == version[1] && release[3] == version[1] &&
		strings.HasPrefix(release[0], version[1]+`.version = "`+version[2]+".") {
		return statements[0]
	}
	return nil
}

// Third-party source modules can have the host project's license or lint
// directives above their own attribution. Check the declaration layout too.
func panelDistribution(source *ast.SourceFile, header string) bool {
	statements := source.Statements.Nodes
	return len(statements) == 3 && strings.Contains(leadingComments(header), "@author mrdoob / http://mrdoob.com/") &&
		ast.IsVariableStatement(statements[0]) && strings.HasPrefix(tsx.Text(source, statements[0]), "var Stats = function () {") &&
		panelRevision.MatchString(tsx.Text(source, statements[0])) &&
		ast.IsExpressionStatement(statements[1]) && ast.IsAssignmentExpression(statements[1].Expression(), true) &&
		strings.HasPrefix(tsx.Text(source, statements[1]), "Stats.Panel = function (name, fg, bg) {") &&
		tsx.Text(source, statements[2]) == "export { Stats as default };"
}

func attributedFunctionCatalog(source *ast.SourceFile, header string) bool {
	statements := source.Statements.Nodes
	if len(statements) < 5 || !strings.Contains(header, "JavaScript implementation") {
		return false
	}
	banner := leadingComments(header)
	if !versionedCopyright.MatchString(banner) || !strings.Contains(banner, "Other contributors:") ||
		!strings.Contains(banner, "Distributed under the BSD License") || !strings.Contains(banner, "* See http") {
		return false
	}
	for _, statement := range statements[:2] {
		if !ast.IsVariableStatement(statement) || !strings.HasPrefix(tsx.Text(source, statement), "let ") {
			return false
		}
	}
	for _, statement := range statements[2 : len(statements)-1] {
		if !ast.IsFunctionDeclaration(statement) {
			return false
		}
	}
	return strings.HasPrefix(tsx.Text(source, statements[len(statements)-1]), "export const ")
}

func contextualizeLibraryProvenance(source *ast.SourceFile, header string, findings []*rule.Finding) {
	if !strings.HasSuffix(source.FileName(), ".js") || len(source.Diagnostics()) != 0 {
		return
	}
	editor := embeddedEditor(source, header)
	panel := panelDistribution(source, header)
	catalog := attributedFunctionCatalog(source, header)
	if editor == nil && !catalog && !panel {
		return
	}
	for _, finding := range findings {
		if finding.String("contextualReason") != "" {
			continue
		}
		switch finding.RuleID() {
		case "long-parameter-list":
			_, pos := containingStatementIndex(source, finding)
			if editor == nil || pos < tsx.Start(source, editor) || pos >= editor.End() {
				continue
			}
		case "var-declaration":
			if !panel {
				continue
			}
		case "unused-local-function":
			statement, pos := containingStatement(source, finding)
			if !catalog || statement == nil || !ast.IsFunctionDeclaration(statement) || statement.Name() == nil ||
				pos > tsx.Start(source, statement.Name()) {
				continue
			}
		default:
			continue
		}
		finding.Set("contextualReason", "This declaration belongs to an attributed library copy. Check the upstream source before editing it.")
	}
}
