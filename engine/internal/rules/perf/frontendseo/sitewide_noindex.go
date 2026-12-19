// Port of lib/performance/frontend/seo/sitewide-noindex.ts.
package frontendseo

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/frontendlifecycle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// The App Router root layout or the Pages Router _app/_document marks every route
// noindex with no condition around it, so a production deploy drops out of search.
const sitewideNoindexRuleID = "next-sitewide-noindex"
const sitewideNoindexContextualReason = "Intentional for private, internal or staging-only apps; confirm this layout ships to the public production site."
const sitewideNoindexMessage = "This site-wide layout marks every route noindex with no environment condition, so search engines drop the whole production site. Set it only outside production (for example when `process.env.VERCEL_ENV !== \"production\"`), or only on the routes that must stay out of search."

// Robots directives are comma-separated; max-image-preview:none must not read as none.
func hasNoindexDirective(content string) bool {
	for directive := range strings.SplitSeq(content, ",") {
		switch jskit.ToLowerCase(jskit.Trim(directive)) {
		case "noindex", "none":
			return true
		}
	}
	return false
}

func literalText(expression *ast.Node) (string, bool) {
	value := sharedmisc.UnwrapExpression(expression)
	if value != nil && ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	return "", false
}

func propertyValue(object *ast.Node, name string) *ast.Node {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	for _, property := range object.Properties() {
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		if key, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); ok && key == name {
			return sharedmisc.UnwrapExpression(property.Initializer())
		}
	}
	return nil
}

// robots: 'noindex' or robots: { index: false }, both written as literals.
func robotsNoindex(robots *ast.Node) bool {
	if robots == nil {
		return false
	}
	if text, ok := literalText(robots); ok {
		return hasNoindexDirective(text)
	}
	index := propertyValue(robots, "index")
	return index != nil && index.Kind == ast.KindFalseKeyword
}

func metadataRobots(sourceFile *ast.SourceFile) *ast.Node {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsVariableStatement(statement) || !ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
			continue
		}
		for _, declaration := range variableDeclarations(statement) {
			if !ast.IsIdentifier(declaration.Name()) || declaration.Name().Text() != "metadata" || declaration.Initializer() == nil {
				continue
			}
			robots := propertyValue(sharedmisc.UnwrapExpression(declaration.Initializer()), "robots")
			if robotsNoindex(robots) {
				return robots
			}
		}
	}
	return nil
}

func attributeText(attributes *ast.Node, name string) (string, bool) {
	for _, attribute := range attributes.Properties() {
		if !ast.IsJsxAttribute(attribute) || !ast.IsIdentifier(attribute.Name()) || attribute.Name().Text() != name {
			continue
		}
		value := attribute.Initializer()
		if value != nil && ast.IsStringLiteral(value) {
			return value.Text(), true
		}
		if value != nil && ast.IsJsxExpression(value) {
			return literalText(value.Expression())
		}
	}
	return "", false
}

// A branch, short-circuit or conditional render means the tag can be environment-gated.
func isConditional(node *ast.Node) bool {
	for current := tsx.Parent(node); current != nil && !ast.IsSourceFile(current); current = tsx.Parent(current) {
		switch current.Kind {
		case ast.KindConditionalExpression, ast.KindIfStatement, ast.KindSwitchStatement:
			return true
		case ast.KindBinaryExpression:
			switch current.AsBinaryExpression().OperatorToken.Kind {
			case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken:
				return true
			}
		}
	}
	return false
}

// robotsMetaTags of sitewide-noindex.ts.
func sitewideNoindexRobotsMetaTags(sourceFile *ast.SourceFile) []*ast.Node {
	var tags []*ast.Node
	var walk func(*ast.Node)
	walk = func(node *ast.Node) {
		if ast.IsJsxSelfClosingElement(node) || ast.IsJsxOpeningElement(node) {
			tag := node.TagName()
			name, _ := attributeText(node.Attributes(), "name")
			name = jskit.ToLowerCase(name)
			content, _ := attributeText(node.Attributes(), "content")
			if ast.IsIdentifier(tag) && tag.Text() == "meta" && (name == "robots" || name == "googlebot") && content != "" && hasNoindexDirective(content) && !isConditional(node) {
				tags = append(tags, node)
			}
		}
		tsx.ForEachChild(node, walk)
	}
	walk(sourceFile.AsNode())
	return tags
}

func CheckSitewideNoindex(sourceFile *ast.SourceFile, context *rule.Context) {
	if !frontendlifecycle.IsSiteWideShell(context.FS(), sourceFile) {
		return
	}
	if robots := metadataRobots(sourceFile); robots != nil {
		context.Report(robots, sitewideNoindexRuleID, sitewideNoindexMessage, sitewideNoindexContextualReason, nil)
	}
	for _, tag := range sitewideNoindexRobotsMetaTags(sourceFile) {
		context.Report(tag, sitewideNoindexRuleID, sitewideNoindexMessage, sitewideNoindexContextualReason, nil)
	}
}
