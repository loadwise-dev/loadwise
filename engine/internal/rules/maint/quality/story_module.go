package quality

import (
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	// An example longer than half of the module limit holds work of its own, so it counts like the other code.
	examplesPerLimit = 2
	// Examples that fill less than half of the file are not what makes it long.
	linesPerExampleLine = 2
)

var (
	storyFileName = jsre.MustCompile(`\.stories\.[cm]?[jt]sx?$`, "i")
	storyMetaKeys = jskit.NewSet("title", "component")
	// With these keys some named exports are not examples.
	storyFilterKeys = jskit.NewSet("includeStories", "excludeStories")
)

// storyModuleContext explains a Storybook file that is over the limit because of its examples. Helpers, sample data
// and imports count against the limit like in any other module.
func storyModuleContext(source *ast.SourceFile, file string, lines int, limit int) string {
	if !storyFileName.Test(file) || !describesStories(storyDescription(source)) {
		return ""
	}
	examples, exampleLines := 0, 0
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !tsx.HasModifier(statement, ast.KindExportKeyword) || !ast.IsVariableStatement(statement) && !ast.IsFunctionDeclaration(statement) {
			continue
		}
		if statementLines := linesOfCode(source, statement); statementLines*examplesPerLimit <= limit {
			examples++
			exampleLines += statementLines
		}
	}
	if exampleLines*linesPerExampleLine < lines || lines-exampleLines > limit {
		return ""
	}
	return "This is a Storybook file with " + strconv.Itoa(examples) + " separate examples, which take " + strconv.Itoa(exampleLines) +
		" of these lines. The code around them stays within the limit."
}

// storyDescription is the default export that Storybook reads, so a component that is only named Story stays reportable.
func storyDescription(source *ast.SourceFile) *ast.Node {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsExportAssignment(statement) || statement.AsExportAssignment().IsExportEquals {
			continue
		}
		exported := ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
		if ast.IsIdentifier(exported) {
			return topLevelValue(source, exported.Text())
		}
		return exported
	}
	return nil
}

func describesStories(description *ast.Node) bool {
	if description == nil || !ast.IsObjectLiteralExpression(description) {
		return false
	}
	described := false
	for _, property := range description.Properties() {
		name := property.Name()
		if name == nil || !ast.IsIdentifier(name) {
			continue
		}
		if storyFilterKeys.Has(name.Text()) {
			return false
		}
		described = described || storyMetaKeys.Has(name.Text())
	}
	return described
}

func topLevelValue(source *ast.SourceFile, name string) *ast.Node {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == name && declaration.Initializer() != nil {
				return ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
			}
		}
	}
	return nil
}
