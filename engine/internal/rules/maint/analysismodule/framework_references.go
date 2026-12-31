package analysismodule

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var sprocketsLibrary = regexp.MustCompile(`^//=\s*link_directory\s+\.\./javascripts\s+\.js$`)
var sprocketsRequire = regexp.MustCompile(`^//=\s*require\s+(?:\./)?([\w-]+)(?:\.js)?$`)

// Only the header contains directives. Linking the directory makes assets
// available, but only an explicit require shows which scripts the bundle uses.
func sprocketsHeader(text string, directive *regexp.Regexp) []string {
	var entries []string
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "//") {
			break
		}
		if match := directive.FindStringSubmatch(line); match != nil {
			entries = append(entries, match[len(match)-1])
		}
	}
	return entries
}

func sprocketsScripts(files vfs.FS, root, manifest, file string) []string {
	if len(sprocketsHeader(readSmallFile(files, root, manifest), sprocketsLibrary)) == 0 {
		return nil
	}
	return sprocketsHeader(readSmallFile(files, root, file), sprocketsRequire)
}

var templateComments = regexp.MustCompile(`(?s)\{\{!--.*?--\}\}|\{\{!.*?\}\}|<!--.*?-->`)
var emberTag = regexp.MustCompile(`(?m)^[\t ]*<([A-Z]\w*(?:::[A-Z]\w*)*)(?:\s|/?>)`)
var componentWord = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func emberComponents(template string) []string {
	var components []string
	for _, match := range emberTag.FindAllStringSubmatch(templateComments.ReplaceAllString(template, ""), -1) {
		name := strings.ReplaceAll(match[1], "::", "/")
		components = append(components, strings.ToLower(componentWord.ReplaceAllString(name, "$1-$2")))
	}
	return components
}

func isEmberComponent(files vfs.FS, root, file string) bool {
	source := createSourceFile(platformJoin(root, file), readSmallFile(files, root, file))
	for _, statement := range source.Statements.Nodes {
		if ast.IsClassDeclaration(statement) && tsx.HasModifier(statement, ast.KindDefaultKeyword) {
			return true
		}
	}
	return false
}

func mongooseExport(target *ast.Node) bool {
	return ast.IsPropertyAccessExpression(target) && target.Name().Text() == "mongoose" &&
		ast.IsIdentifier(target.Expression()) && target.Expression().Text() == "exports"
}

func eggMongooseEnabled(files vfs.FS, root, file string) bool {
	source := createSourceFile(platformJoin(root, file), readSmallFile(files, root, file))
	enabled := false
	for _, statement := range source.Statements.Nodes {
		if !ast.IsExpressionStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
			continue
		}
		assignment := statement.Expression().AsBinaryExpression()
		target := assignment.Left
		if ast.IsModuleExportsAccessExpression(target) || ast.IsPropertyAccessExpression(target) && mongooseExport(target.Expression()) {
			return false
		}
		if !mongooseExport(target) {
			continue
		}
		fields := configFields(assignment.Right)
		pkg, flag := fields["package"], fields["enable"]
		enabled = assignment.OperatorToken.Kind == ast.KindEqualsToken && pkg != nil && ast.IsStringLiteral(pkg) &&
			pkg.Text() == "egg-mongoose" && flag != nil && flag.Kind == ast.KindTrueKeyword
	}
	return enabled
}

// An Egg model factory returns app.mongoose.model(...), often through a local const.
func eggModelFactory(files vfs.FS, root, file string) bool {
	source := createSourceFile(platformJoin(root, file), readSmallFile(files, root, file))
	factory := commonJSValue(source)
	if factory == nil || !(ast.IsArrowFunction(factory) || ast.IsFunctionExpression(factory)) || len(tsx.Parameters(factory)) != 1 {
		return false
	}
	app := tsx.Parameters(factory)[0].Name()
	if !ast.IsIdentifier(app) {
		return false
	}
	call := factory.Body()
	if call == nil {
		return false
	}
	if ast.IsBlock(call) {
		statements := tsx.Statements(call)
		if len(statements) == 0 || !ast.IsReturnStatement(statements[len(statements)-1]) {
			return false
		}
		call = statements[len(statements)-1].Expression()
	}
	if call == nil || !ast.IsCallExpression(call) || len(tsx.Arguments(call)) < 2 {
		return false
	}
	receiver := memberCallReceiver(call, "model")
	if receiver == nil {
		return false
	}
	owner := architecture.ResolvedPath(receiver)
	return ast.IsPropertyAccessExpression(owner) && owner.Name().Text() == "mongoose" &&
		ast.IsIdentifier(owner.Expression()) && owner.Expression().Text() == app.Text()
}
