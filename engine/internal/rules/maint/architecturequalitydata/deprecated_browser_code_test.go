package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func deprecatedReason(t *testing.T, name, manifest, code string) string {
	t.Helper()
	folder := "app"
	if name == "package script" {
		folder = "scripts"
	}
	return reasonAt(t, name, folder+"/page.js", code, map[string]string{"/repo/package.json": manifest})
}

func reasonAt(t *testing.T, name, file, code string, project map[string]string) string {
	t.Helper()
	path := "/repo/" + file
	project[path] = code
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: tspath.Path(path)}, code, core.ScriptKindJS)
	files := vfstest.FromMap(project, true)
	findings := CheckDeprecatedApis(source, file)
	ContextualizePunycodeImport(files, source, findings)
	if len(findings) != 1 {
		t.Errorf("%s: got %d findings, want 1", name, len(findings))
		return ""
	}
	return findings[0].String("contextualReason")
}

// A bundler decides nothing for the backend, the unit tests and the browser drivers of the same project.
func TestURLOutsideTheBundle(t *testing.T) {
	const native = `{"dependencies":{"react-native":"1","url":"0.11"}}`
	const plain = "import { parse } from 'url'; export const host = (link) => parse(link).host;"
	const root = "/repo/package.json"
	for _, sample := range []struct {
		name, file, code string
		manifests        map[string]string
		bundled          bool
	}{
		{"mobile package of a workspace", "apps/mobile/src/link.js", plain, map[string]string{root: `{"devDependencies":{"eslint":"9"}}`, "/repo/apps/mobile/package.json": native}, true},
		{"server below a mobile root", "packages/orders/src/link.js", plain, map[string]string{root: native, "/repo/packages/orders/package.json": `{"dependencies":{"express":"4"}}`}, false},
		{"serverless function", "api/link.js", plain, map[string]string{root: native}, false},
		{"server in the same package", "src/link.js", plain, map[string]string{root: `{"dependencies":{"react-native":"1","url":"0.11","express":"4"}}`}, false},
		{"reads a request", "src/link.js", "import url from 'url'; export const path = (req) => url.parse(req.url).pathname;", map[string]string{root: native}, false},
		{"unit test", "src/link.test.js", plain, map[string]string{root: native}, false},
	} {
		if reason := reasonAt(t, sample.name, sample.file, sample.code, sample.manifests); (reason != "") != sample.bundled {
			t.Errorf("%s: reason = %q, want contextual = %v", sample.name, reason, sample.bundled)
		}
	}
}

func TestBundledURLAndPunycode(t *testing.T) {
	const bundled = `{"dependencies":{"url":"0.11"},"devDependencies":{"webpack":"5"}}`
	const native = `{"dependencies":{"react-native":"1","url":"0.11"}}`
	const browser = "const url = require('url'); module.exports = () => url.parse(window.location.href);"
	const page = "import punycode from 'punycode'; export const host = () => punycode.toUnicode(location.host);"
	const plain = "import { parse } from 'url'; export const host = (link) => parse(link).host;"
	for _, sample := range []struct {
		name, manifest, code string
		bundled              bool
	}{
		{"reads the window", bundled, browser, true},
		{"shim only", `{"devDependencies":{"webpack":"5"}}`, browser, false},
		{"uses the DOM library", bundled, "import $ from 'jquery'; import { parse } from 'url'; $('a').each((i, a) => parse(a.href));", true},
		{"React Native package", native, plain, true},
		{"punycode in a page", `{"dependencies":{"punycode":"2"},"devDependencies":{"webpack":"5"}}`, page, true},
		{"punycode not installed", bundled, page, false},
		{"punycode with Vite", `{"dependencies":{"punycode":"2"},"devDependencies":{"vite":"5"}}`, page, false},
		{"package script", native, plain, false},
		{"no bundler", `{}`, browser, false},
		{"no browser sign", bundled, plain, false},
		{"own window name", bundled, "const url = require('url'); const window = {}; url.parse(window.link);", false},
		{"window parameter", bundled, "const url = require('url'); module.exports = (window) => url.parse(window.link);", false},
		{"runs on the server too", bundled, "const url = require('url'); module.exports = (link) => url.parse(typeof window === 'undefined' ? link : window.location.href);", false},
		{"page function of a crawler", bundled, "const puppeteer = require('puppeteer'); const url = require('url'); module.exports = async (page) => url.parse(await page.evaluate(() => window.location.href));", false},
		{"named built-in", bundled, "const url = require('node:url'); url.parse(window.location.href);", false},
		{"another built-in", bundled, browser + " require('fs');", false},
		{"desktop renderer", `{"dependencies":{"url":"0.11"},"devDependencies":{"webpack":"5","electron":"1"}}`, browser, false},
		{"React Native without the package", `{"dependencies":{"react-native":"1"}}`, plain, false},
	} {
		if reason := deprecatedReason(t, sample.name, sample.manifest, sample.code); (reason != "") != sample.bundled {
			t.Errorf("%s: reason = %q, want contextual = %v", sample.name, reason, sample.bundled)
		}
	}
}
