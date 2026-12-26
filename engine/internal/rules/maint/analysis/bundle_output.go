package analysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A bundler's output can be reformatted to short lines, so it does not read as minified. What the bundler writes
// into the head of the file still gives it away.
var (
	bundlerHeader  = jsre.MustCompile(`(?:^\s*\/\*!? *For license information please see \S+\.LICENSE)|function webpackUniversalModuleDefinition\(|\/\*{6}\/[^\n]*\/\/ webpackBootstrap`, "")
	bundleFileName = jsre.MustCompile(`[.-]bundle\.[cm]?js$`, "i")
	javaScriptName = jsre.MustCompile(`\.[cm]?js$`, "i")
)

const (
	bundlerHeaderLength = 2048
	// Scripts named like `measure-web-bundle.js` are written by hand and stay far below this.
	largeBundleCharacters = 50_000
)

func bundlerOutput(file *ast.SourceFile, path string) bool {
	if !javaScriptName.Test(path) {
		return false
	}
	text := file.Text()
	header := text[:tsx.ByteOffset(text, bundlerHeaderLength)]
	if bundlerHeader.Test(header) || standaloneWebpackBootstrap(file, header) {
		return true
	}
	return bundleFileName.Test(path) && jskit.Length(text) > largeBundleCharacters
}

// Reformatting can put Webpack's separator on its own line. Require the
// bootstrap invocation and runtime together, with no local statements beside it.
func standaloneWebpackBootstrap(file *ast.SourceFile, header string) bool {
	loader := strings.Index(header, "function __webpack_require__(")
	if loader < 0 || !singleScriptExpression(file) {
		return false
	}
	statements := file.Statements.Nodes
	statement := statements[len(statements)-1]
	start := tsx.Start(file, statement)
	return start < loader && ast.IsCallExpression(statement.Expression()) &&
		strings.HasSuffix(strings.TrimSpace(header[:start]), "/******/") &&
		strings.HasPrefix(header[start:], "(function (modules) { // webpackBootstrap")
}
