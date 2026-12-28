package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPunycodeBundledIntoABrowserExtension(t *testing.T) {
	const extension = `{"dependencies":{"punycode":"2"},"devDependencies":{"esbuild":"1","webextension-polyfill":"1"}}`
	const code = "const punycode = require('punycode'); exports.host = (name) => punycode.toASCII(name);"
	for _, sample := range []struct {
		name, file, code, manifest string
		contextual                 bool
	}{
		{"extension", "shared/https.js", code, extension, true},
		{"undeclared package", "shared/https.js", code, `{"devDependencies":{"esbuild":"1","webextension-polyfill":"1"}}`, false},
		{"no bundler", "shared/https.js", code, `{"dependencies":{"punycode":"2","webextension-polyfill":"1"}}`, false},
		{"web page", "shared/https.js", code, `{"dependencies":{"punycode":"2","react-dom":"1"},"devDependencies":{"vite":"1"}}`, false},
		{"another built-in", "shared/https.js", code + " require('fs');", extension, false},
		{"named built-in", "shared/https.js", "const punycode = require('node:punycode');", extension, false},
		{"script", "scripts/https.js", code, extension, false},
	} {
		path := "/repo/" + sample.file
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: tspath.Path(path)}, sample.code, core.ScriptKindJS)
		files := vfstest.FromMap(map[string]string{"/repo/package.json": sample.manifest, path: sample.code}, true)
		findings := CheckDeprecatedApis(source, sample.file)
		ContextualizePunycodeImport(files, source, findings)
		if len(findings) != 1 {
			t.Errorf("%s: got %d findings, want 1", sample.name, len(findings))
			continue
		}
		if reason := findings[0].String("contextualReason"); (reason != "") != sample.contextual {
			t.Errorf("%s: reason = %q, want contextual = %v", sample.name, reason, sample.contextual)
		}
	}
}
