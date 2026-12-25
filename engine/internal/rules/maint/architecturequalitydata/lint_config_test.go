package architecturequalitydata

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func contextOfRule(t *testing.T, fileSystem vfs.FS, file, code, ruleID string) string {
	t.Helper()
	path := "/p/" + file
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: tspath.Path(path)}, code, core.GetScriptKindFromFileName(path))
	for _, finding := range CheckModernSyntaxWith(fileSystem, nil, source, file, nil) {
		if finding.RuleID() == ruleID {
			return finding.String("contextualReason")
		}
	}
	t.Fatalf("%s: no %s finding", file, ruleID)
	return ""
}

func TestLintConfigSwitchesVarOff(t *testing.T) {
	const file = "src/pages/a.ts"
	for name, sample := range map[string]struct {
		files map[string]string
		off   bool
	}{
		"no config":          {map[string]string{}, false},
		"json with comments": {map[string]string{".eslintrc.json": `{ /* old */ "extends": "x", "rules": { "no-var": "off" } } // end`}, true},
		"json number":        {map[string]string{".eslintrc": `{"rules":{"no-var":[0]}}`}, true},
		"yaml is not read":   {map[string]string{"src/.eslintrc.yml": "rules:\n  no-var: error\n", ".eslintrc.json": `{"rules":{"no-var":"off"}}`}, false},
		"manifest":           {map[string]string{"package.json": `{"eslintConfig":{"rules":{"no-var":"off"}}}`}, true},
		"plain manifest":     {map[string]string{"src/package.json": `{"name":"a"}`, ".eslintrc.json": `{"rules":{"no-var":"off"}}`}, true},
		"warns":              {map[string]string{".eslintrc.json": `{"rules":{"no-var":"warn"}}`}, false},
		"other rule":         {map[string]string{".eslintrc.json": `{"rules":{"no-console":"off"}}`}, false},
		"broken json":        {map[string]string{".eslintrc.json": `{"rules":{"no-var":"off"}`}, false},

		"nearer config turns on":  {map[string]string{".eslintrc.json": `{"rules":{"no-var":"off"}}`, "src/.eslintrc.json": `{"rules":{"no-var":"error"}}`}, false},
		"nearer config turns off": {map[string]string{".eslintrc.json": `{"rules":{"no-var":"error"}}`, "src/.eslintrc.json": `{"rules":{"no-var":"off"}}`}, true},
		"nearer config silent":    {map[string]string{".eslintrc.json": `{"rules":{"no-var":"off"}}`, "src/.eslintrc.json": `{"rules":{}}`}, true},
		"nearer preset":           {map[string]string{".eslintrc.json": `{"rules":{"no-var":"off"}}`, "src/.eslintrc.json": `{"extends":"airbnb"}`}, false},
		"root stops":              {map[string]string{".eslintrc.json": `{"rules":{"no-var":"off"}}`, "src/.eslintrc.json": `{"root":true}`}, false},
		"root false":              {map[string]string{".eslintrc.json": `{"rules":{"no-var":"off"}}`, "src/.eslintrc.json": `{"root":false}`}, true},
		"other folder":            {map[string]string{"lib/.eslintrc.json": `{"rules":{"no-var":"off"}}`}, false},
		"outside the scan":        {map[string]string{"../.eslintrc.json": `{"rules":{"no-var":"off"}}`}, false},
		"script before json":      {map[string]string{".eslintrc.js": `module.exports = {rules: {"no-var": "error"}}`, ".eslintrc.json": `{"rules":{"no-var":"off"}}`}, false},

		"override for scripts":     {map[string]string{".eslintrc.json": `{"overrides":[{"files":"*.js","rules":{"no-var":"off"}}]}`}, false},
		"override for this kind":   {map[string]string{".eslintrc.json": `{"rules":{"no-var":2},"overrides":[{"files":["*.{ts,tsx}"],"rules":{"no-var":"off"}}]}`}, true},
		"override for the folder":  {map[string]string{".eslintrc.json": `{"overrides":[{"files":["src/**/*.ts"],"rules":{"no-var":"off"}}]}`}, true},
		"override turns on":        {map[string]string{".eslintrc.json": `{"rules":{"no-var":0},"overrides":[{"files":["*.ts"],"rules":{"no-var":"error"}}]}`}, false},
		"later override wins":      {map[string]string{".eslintrc.json": `{"overrides":[{"files":"*.ts","rules":{"no-var":0}},{"files":"src/**","rules":{"no-var":2}}]}`}, false},
		"override excludes file":   {map[string]string{".eslintrc.json": `{"overrides":[{"files":"*.ts","excludedFiles":"a.ts","rules":{"no-var":0}}]}`}, false},
		"override with preset":     {map[string]string{".eslintrc.json": `{"rules":{"no-var":0},"overrides":[{"files":"*.ts","extends":"x"}]}`}, false},
		"unknown glob turns off":   {map[string]string{".eslintrc.json": `{"overrides":[{"files":"*.@(ts|js)","rules":{"no-var":0}}]}`}, false},
		"unknown glob, other rule": {map[string]string{".eslintrc.json": `{"rules":{"no-var":0},"overrides":[{"files":"*.@(ts|js)","rules":{"semi":0}}]}`}, true},

		"script":                {map[string]string{".eslintrc.js": `const OFF = 0; module.exports = { rules: { ...shared, "no-var": OFF } }`}, true},
		"spread after rule":     {map[string]string{".eslintrc.js": `module.exports = { rules: { "no-var": 0, ...shared } }`}, false},
		"script changed later":  {map[string]string{".eslintrc.js": `module.exports = { rules: { "no-var": 0 } }; module.exports.rules["no-var"] = 2;`}, false},
		"computed severity":     {map[string]string{".eslintrc.js": `module.exports = { rules: { "no-var": process.env.CI ? 2 : 0 } }`}, false},
		"exported by function":  {map[string]string{".eslintrc.cjs": `module.exports = make({ rules: { "no-var": 0 } })`}, false},
		"flat":                  {map[string]string{"eslint.config.mjs": `export default [...base, { files: ["src/**/*.ts"], rules: { "no-var": "off" } }]`}, true},
		"flat, preset later":    {map[string]string{"eslint.config.mjs": `export default [{ rules: { "no-var": "off" } }, ...base]`}, false},
		"flat, other files":     {map[string]string{"eslint.config.mjs": `export default [{ files: ["*.ts"], rules: { "no-var": "off" } }]`}, false},
		"flat, file ignored":    {map[string]string{"eslint.config.mjs": `export default [{ ignores: ["src/**"], rules: { "no-var": "off" } }]`}, false},
		"flat, turned on later": {map[string]string{"eslint.config.mjs": `export default [{ rules: { "no-var": "off" } }, { rules: { "no-var": "warn" } }]`}, false},
		"defineConfig":          {map[string]string{"eslint.config.ts": `import { defineConfig } from "eslint/config"; const config = defineConfig([{ extends: [base], rules: { "no-var": "off" } }]); export default config;`}, true},
		"own defineConfig":      {map[string]string{"eslint.config.ts": `import { defineConfig } from "./lint"; export default defineConfig([{ rules: { "no-var": "off" } }]);`}, false},
		"config changed later":  {map[string]string{"eslint.config.js": `const config = [{ rules: { "no-var": "off" } }]; config.push(strict); export default config;`}, false},
		"flat configs agree":    {map[string]string{"eslint.config.mjs": `export default [{ rules: { "no-var": "off" } }]`, "src/eslint.config.mjs": `export default [{ rules: { "no-var": 0 } }]`}, true},
		"flat configs disagree": {map[string]string{"eslint.config.mjs": `export default [{ rules: { "no-var": "error" } }]`, "src/eslint.config.mjs": `export default [{ rules: { "no-var": "off" } }]`}, false},
		"both formats":          {map[string]string{"eslint.config.js": `export default [{ rules: { "no-var": "off" } }]`, ".eslintrc.json": `{"rules":{"no-var":"error"}}`}, false},
	} {
		files := map[string]string{}
		for path, text := range sample.files {
			files[tspath.NormalizePath("/p/"+path)] = text
		}
		reason := contextOfRule(t, vfstest.FromMap(files, true), file, "export function load() { var a = 1; return a; }", "var-declaration")
		if (reason != "") != sample.off {
			t.Errorf("%s: reason = %q, want off = %v", name, reason, sample.off)
		}
	}
}

func TestLintConfigSwitchesRestParametersOff(t *testing.T) {
	const code = "export function first() { return arguments[0]; }"
	for config, off := range map[string]bool{
		`{"rules":{"prefer-rest-params":"off"}}`: true,
		`{"rules":{"no-var":"off"}}`:             false,
	} {
		files := vfstest.FromMap(map[string]string{"/p/.eslintrc.json": config}, true)
		if reason := contextOfRule(t, files, "a.ts", code, "arguments-object"); (reason != "") != off {
			t.Errorf("%s: reason = %q, want off = %v", config, reason, off)
		}
	}
}

func TestLintCommentWinsOverTheConfig(t *testing.T) {
	files := vfstest.FromMap(map[string]string{"/p/.eslintrc.json": `{"rules":{"no-var":"off"}}`}, true)
	for comment, off := range map[string]bool{
		`/* eslint no-var: "error" */`: false,
		`/* eslint semi: "error" */`:   true,
	} {
		code := comment + "\nexport function load() { var a = 1; return a; }"
		if reason := contextOfRule(t, files, "a.ts", code, "var-declaration"); (reason != "") != off {
			t.Errorf("%s: reason = %q, want off = %v", comment, reason, off)
		}
	}
}

func TestFoldersUpToTheScanRoot(t *testing.T) {
	for _, sample := range []struct {
		root, fileName string
		want           []string
	}{
		{"/p", "/p/src/a.ts", []string{"/p/src", "/p"}},
		{"", "/src/a.ts", []string{"/src", "/"}},
		{"C:", "C:/src/a.ts", []string{"C:/src", "C:"}},
	} {
		if folders := foldersUpTo(sample.root, sample.fileName); !slices.Equal(folders, sample.want) {
			t.Errorf("%q in %q: got %q, want %q", sample.fileName, sample.root, folders, sample.want)
		}
	}
}

// countingFiles is a scan's file system that counts the reads of ESLint configs.
type countingFiles struct {
	vfs.FS
	scan  *rule.Scan
	reads int
}

func (files *countingFiles) LoadwiseScan() *rule.Scan { return files.scan }

func (files *countingFiles) ReadFile(path string) (string, bool) {
	if tspath.GetBaseFileName(path) == ".eslintrc.json" {
		files.reads++
	}
	return files.FS.ReadFile(path)
}

func TestLintConfigIsReadOncePerScan(t *testing.T) {
	files := &countingFiles{
		FS:   vfstest.FromMap(map[string]string{"/p/.eslintrc.json": `{"rules":{"no-var":"off"}}`}, true),
		scan: &rule.Scan{SharesDiskAnswers: true},
	}
	for _, file := range []string{"a.ts", "b.ts", "src/c.ts"} {
		if contextOfRule(t, files, file, "export function load() { var a = 1; var b = a; return b; }", "var-declaration") == "" {
			t.Errorf("%s: the config was not applied", file)
		}
	}
	if files.reads != 1 {
		t.Errorf("read the config %d times, want 1", files.reads)
	}
}
