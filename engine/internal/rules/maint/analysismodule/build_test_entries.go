package analysismodule

import (
	"io/fs"
	"path"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A TestCafe invocation names its browser before the source folder. Only take
// an explicit local path, not shell substitutions, flags or glob patterns.
var testCafeCommand = regexp.MustCompile(`^(?:npx +)?testcafe +(?:"[^"\r\n]+"|'[^'\r\n]+'|[\w:.,-]+) +(?:\./)?([\w.-]+(?:/[\w.-]+)*)/?(?:\s|$)`)

func testCafeDirectory(script any, directory string) string {
	command, _ := script.(string)
	match := testCafeCommand.FindStringSubmatch(strings.TrimSpace(command))
	if match == nil {
		return ""
	}
	folder := match[1]
	if !fs.ValidPath(folder) || strings.HasPrefix(folder, "-") {
		return ""
	}
	return path.Join(directory, folder)
}

// A helper in the same folder need not register a suite with TestCafe.
func registersTestCafeSuite(file, text string) bool {
	if !strings.Contains(text, "fixture") || !strings.Contains(text, "test") {
		return false
	}
	fixture := false
	for _, statement := range tsx.Statements(createSourceFile(file, text).AsNode()) {
		if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.Expression()) {
			continue
		}
		callee := statement.Expression().Expression()
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "page" && ast.IsCallExpression(callee.Expression()) {
			callee = callee.Expression().Expression()
		}
		if !ast.IsIdentifier(callee) {
			continue
		}
		if callee.Text() == "fixture" {
			fixture = true
		} else if fixture && callee.Text() == "test" {
			return true
		}
	}
	return false
}

// Only statically listed test modules, not helpers or files in data/deps.
var bazelTestLibrary = regexp.MustCompile(`(?m)^(?:\w+_)?ts_library\(\s*name\s*=\s*"\w+_test"\s*,\s*testonly\s*=\s*True\s*,\s*srcs\s*=\s*\[\s*("[\w.-]+"(?:\s*,\s*"[\w.-]+")*)\s*,?\s*\]\s*[,)]`)
var bazelTestModule = regexp.MustCompile(`"([\w.-]+_test[.]ts)"`)

func bazelTestSources(text string) []string {
	var files []string
	for _, library := range bazelTestLibrary.FindAllStringSubmatch(text, -1) {
		for _, match := range bazelTestModule.FindAllStringSubmatch(library[1], -1) {
			files = append(files, match[1])
		}
	}
	return files
}
