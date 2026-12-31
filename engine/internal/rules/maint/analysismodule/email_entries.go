package analysismodule

import (
	"io/fs"
	"path"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var reactEmailCommand = regexp.MustCompile(`^(?:dotenv(?: +-e +[\w./-]+)? +-- +)?(?:npx +)?email +dev +--dir(?:=| +)(?:\./)?([\w.-]+(?:/[\w.-]+)*)/?(?: +--port +\d+)?$`)

func reactEmailFolders(directory string, scripts []any) []string {
	var folders []string
	for _, value := range scripts {
		script, _ := value.(string)
		match := reactEmailCommand.FindStringSubmatch(strings.TrimSpace(script))
		if match != nil && fs.ValidPath(match[1]) && match[1] != "." {
			folders = append(folders, path.Join(directory, match[1])+"/")
		}
	}
	return folders
}

func isReactEmailPreview(files vfs.FS, root, file string, folders []string) bool {
	for _, folder := range folders {
		// Private templates and static assets are not preview entries.
		relative, inside := strings.CutPrefix(file, folder)
		if !inside || strings.HasPrefix(relative, "_") || strings.Contains(relative, "/_") ||
			strings.HasPrefix(relative, ".") || strings.Contains(relative, "/.") || staticAssetFolder.Test(file) {
			continue
		}
		text := readSmallFile(files, root, file)
		if !strings.Contains(text, "default") || !strings.Contains(text, "<") {
			return false
		}
		return defaultReturnsJSX(createSourceFile(platformJoin(root, file), text))
	}
	return false
}

func defaultReturnsJSX(source *ast.SourceFile) bool {
	component := defaultConfigValue(source)
	if component == nil || !(ast.IsFunctionDeclaration(component) || ast.IsFunctionExpression(component) || ast.IsArrowFunction(component)) {
		return false
	}
	body := component.Body()
	if body == nil {
		return false
	}
	if !ast.IsBlock(body) {
		return jsxResult(body)
	}
	for _, statement := range tsx.Statements(body) {
		if ast.IsReturnStatement(statement) && statement.Expression() != nil && jsxResult(statement.Expression()) {
			return true
		}
	}
	return false
}

func jsxResult(expression *ast.Node) bool {
	value := outerExpression(expression)
	return ast.IsJsxElement(value) || ast.IsJsxFragment(value) || ast.IsJsxSelfClosingElement(value)
}
