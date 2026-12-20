package loggerconfig

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func declarationIn(t *testing.T, fileName string) *ast.Node {
	t.Helper()
	file := parser.ParseSourceFile(
		ast.SourceFileParseOptions{FileName: fileName, Path: tspath.ToPath(fileName, "", false)},
		"export declare class Logger {}",
		core.ScriptKindTS,
	)
	return file.Statements.Nodes[0]
}

func TestDeclaringPackage(t *testing.T) {
	cases := []struct {
		fileName string
		want     string
		found    bool
	}{
		{"/app/src/index.ts", "", false},
		{"/app/node_modules/pino/index.d.ts", "pino", true},
		{"/app/node_modules/@types/bunyan/index.d.ts", "bunyan", true},
		{"/app/node_modules/@nestjs/common/services/logger.service.d.ts", "@nestjs/common", true},
		{"/app/node_modules/a/node_modules/winston/lib/winston.d.ts", "winston", true},
	}
	for _, testCase := range cases {
		got, found := DeclaringPackage(declarationIn(t, testCase.fileName))
		if got != testCase.want || found != testCase.found {
			t.Errorf("DeclaringPackage(%q) = (%q, %v), want (%q, %v)", testCase.fileName, got, found, testCase.want, testCase.found)
		}
	}
}

func publishedKeys(t *testing.T, files map[string]string, filename string) []string {
	t.Helper()
	return NextPublishedEnvKeys(vfstest.FromMap(files, true), filename).Values()
}

func equalStrings(left []string, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func TestNextPublishedEnvKeys(t *testing.T) {
	const config = `
const apiUrl = 'https://example.test';
/** @type {import('next').NextConfig} */
const nextConfig = {
  env: {
    SITE: 'main',
    apiUrl,
    FROM_ENV: process.env.REGION || 'eu',
    API_KEY: 'hidden-by-name',
    FROM_SECRET: process.env.SECRET_VALUE ?? 'x',
    NODE_CUSTOM: 'reserved',
    DYNAMIC: process.env.OTHER,
  },
};
module.exports = nextConfig;
`
	files := map[string]string{
		"/repo/package.json":          "{}",
		"/repo/next.config.js":        config,
		"/repo/src/page.tsx":          "",
		"/repo/other/package.json":    "{}",
		"/repo/other/next.config.mjs": "export default { env: { A: 'a' } };",
	}
	want := []string{"SITE", "apiUrl", "FROM_ENV"}
	if got := publishedKeys(t, files, "/repo/src/page.tsx"); !equalStrings(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
	if got := publishedKeys(t, files, "/repo/other/x.ts"); !equalStrings(got, []string{"A"}) {
		t.Errorf("other keys = %v, want [A]", got)
	}
	if got := publishedKeys(t, files, "relative/page.tsx"); len(got) != 0 {
		t.Errorf("relative filename keys = %v, want none", got)
	}
}

func TestNextPublishedEnvKeysRejectsUnsafeConfigs(t *testing.T) {
	cases := map[string]string{
		"two config files": "",
		"webpack":          "module.exports = { webpack: () => 1, env: { A: 'a' } };",
		"duplicate key":    "module.exports = { env: { A: 'a', A: 'b' } };",
		"parse error":      "module.exports = { env: { A: 'a' ",
		"not an object":    "module.exports = makeConfig();",
	}
	for name, text := range cases {
		files := map[string]string{"/repo/package.json": "{}", "/repo/next.config.js": text}
		if name == "two config files" {
			files["/repo/next.config.js"] = "module.exports = { env: { A: 'a' } };"
			files["/repo/next.config.ts"] = "export default { env: { A: 'a' } };"
		}
		if got := publishedKeys(t, files, "/repo/page.ts"); len(got) != 0 {
			t.Errorf("%s: keys = %v, want none", name, got)
		}
	}
}

func TestNextPublishedEnvKeysStopsAtGitRoot(t *testing.T) {
	files := map[string]string{
		"/repo/package.json":       "{}",
		"/repo/next.config.js":     "module.exports = { env: { A: 'a' } };",
		"/repo/pkg/.git/HEAD":      "",
		"/repo/pkg/src/page.ts":    "",
		"/repo/pkg/package.json/x": "",
	}
	if got := publishedKeys(t, files, "/repo/pkg/src/page.ts"); len(got) != 0 {
		t.Errorf("keys = %v, want none", got)
	}
}

func TestOptionValueZeroIsUndefined(t *testing.T) {
	if !(OptionValue{}).isUndefined() || (OptionValue{Unknown: true}).isUndefined() {
		t.Error("the zero OptionValue must be the TS undefined and Unknown must not be")
	}
}
