package analysis

import (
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
	if bundlerHeader.Test(text[:tsx.ByteOffset(text, bundlerHeaderLength)]) {
		return true
	}
	return bundleFileName.Test(path) && jskit.Length(text) > largeBundleCharacters
}
