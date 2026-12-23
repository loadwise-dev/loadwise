package analysismodule

import (
	"strings"
	"testing"
)

func TestWebpackNestedConstantSource(t *testing.T) {
	files := []string{"app/src/assets/index.js", "app/src/assets/index.ts", "app/webpack/app.js"}
	const config = "app/webpack.config.js"
	const source = `const path = require('node:path');
const folder = path.resolve(__dirname, 'src/assets');
module.exports = {entry: path.resolve(folder, 'index.js')};`
	inventory := append([]string{config}, files...)
	assertEntryPoints(t, "/project", map[string]string{config: source}, inventory, files, files[:1], files[1:])
	for _, disabled := range []string{
		strings.Replace(source, "'node:path'", "'./local'", 1),
		strings.Replace(source, "const folder", "let folder", 1),
		strings.Replace(source, "'index.js'", "dynamic", 1),
		source + "\nmodule.exports.entry = './different';",
	} {
		assertEntryPoints(t, "/project", map[string]string{config: disabled}, inventory, files, nil, files)
	}
}

func TestBazelStaticTestSources(t *testing.T) {
	files := []string{"ui/component_test.ts", "ui/orphan_test.ts", "ui/helper.ts", "ui/old_test.ts", "unused/component_test.ts"}
	build := `load("//build:defs.bzl", "ui_ts_library")
ui_ts_library(
    name = "widget_test",
    testonly = True,
    srcs = [
        "component_test.ts",
        "helper.ts",
    ],
    deps = ["//some:library"],
)
# ui_ts_library(name = "old_test", testonly = True, srcs = ["old_test.ts"])
ui_ts_library(name = "disabled_test", testonly = True, srcs = [
    # once enabled, "old_test.ts",
])
ui_ts_library(name = "other_test", srcs = ["orphan_test.ts"])`
	for _, name := range []string{"ui/BUILD", "ui/BUILD.bazel"} {
		inventory := append([]string{name}, files...)
		assertEntryPoints(t, "/project", map[string]string{name: build}, inventory, files, files[:1], files[1:])
		for _, disabled := range []string{strings.Replace(build, "testonly = True", "testonly = False", 1), strings.Replace(build, "srcs =", "data =", 1)} {
			assertEntryPoints(t, "/project", map[string]string{name: disabled}, inventory, files, nil, files)
		}
	}
	inventory := append([]string{"ui/BUILD", "ui/BUILD.bazel"}, files...)
	contents := map[string]string{
		"ui/BUILD":       strings.Replace(build, "component_test.ts", "old_test.ts", 1),
		"ui/BUILD.bazel": build,
	}
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
}

func TestTestCafeDiscoversRegisteredTestsOnly(t *testing.T) {
	files := []string{"app/browser/login.ts", "app/browser/helper.ts", "app/browser/orphan.ts", "app/unused/login.ts"}
	manifest := `{"scripts":{"ci":"testcafe \"chrome --window-size='1920,1080'\" browser/ --skip-js-errors"},"devDependencies":{"testcafe":"1"}}`
	const suite = "fixture('Login').page(url); test('loads', async t => {});"
	contents := map[string]string{"app/package.json": manifest, files[0]: suite, files[1]: "export const helper = 1", files[2]: "// " + suite + "\ntest('unregistered',()=>{});", files[3]: suite}
	inventory := append([]string{"app/package.json"}, files...)
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
	for _, disabled := range []string{
		strings.Replace(manifest, "testcafe ", "echo testcafe ", 1),
		strings.Replace(manifest, "testcafe\":", "other\":", 1),
		strings.Replace(manifest, "browser/", "browser/**", 1),
	} {
		contents["app/package.json"] = disabled
		assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
	}
}
