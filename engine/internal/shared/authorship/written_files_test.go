package authorship

import "testing"

func TestWrittenFiles(t *testing.T) {
	for _, test := range []struct {
		name, producer, text, file string
		want                       bool
	}{
		{"codegen key", "codegen.ts", "export default { schema: './api.ts', generates: { './src/api/schema.ts': { plugins } } }", "src/api/schema.ts", true},
		{"codegen key in a package", "apps/web/codegen.js", "module.exports = { generates: { 'src/schema.ts': {} } }", "apps/web/src/schema.ts", true},
		{"codegen target table", "codegen.ts", "const targets = { admin: 'src/admin/types.ts' };\nexport default { generates: { [targets.admin]: {} } }", "src/admin/types.ts", true},
		{"codegen schema", "codegen.ts", "export default { schema: './src/schema.ts', generates: { 'src/out.ts': {} } }", "src/schema.ts", false},
		{"codegen document list", "codegen.ts", "export default { documents: ['src/query.ts', 'src/list.ts'], generates: { 'src/out.ts': {} } }", "src/list.ts", false},
		{"codegen import", "codegen.ts", "import { plugins } from './src/plugins.ts';\nexport default { generates: { 'src/out.ts': {} } }", "src/plugins.ts", false},
		{"yaml", "codegen.yml", "schema: ./api.graphql\ngenerates:\n  # types\n  ./src/types.ts:\n    plugins:\n      - typescript\n", "src/types.ts", true},
		{"yaml after generates", "codegen.yml", "generates:\n  src/out.ts:\n    plugins: []\nhooks:\n  src/hook.ts:\n", "src/hook.ts", false},
		{"write", "scripts/generate-icons.js", "fs.writeFileSync('src/icons.ts', icons.join())", "src/icons.ts", true},
		{"write through join", "scripts/generate-icons.js", "await fs.writeFile(path.join(__dirname, '../src/icons.ts'), icons)", "src/icons.ts", true},
		{"named output", "scripts/generate-icons.js", "const OUTPUT_FILE = path.resolve(__dirname, '..', 'src/icons.ts');\nwrite(OUTPUT_FILE)", "src/icons.ts", true},
		{"copy", "tools/copy-libs.mjs", "copyFile(path.join(root, 'node_modules/a/a.js'), 'static/a.js')", "static/a.js", true},
		{"copy source", "tools/copy-libs.mjs", "copyFile('static/a.js', 'dist/a.js')", "static/a.js", false},
		{"target table", "tools/update-libs.js", "const list = [{ src: '../node_modules/a/a.js', target: 'a.js' }];\nfor (const { target } of list) join(here, '../libs/', target)", "libs/a.js", true},
		{"target table names another folder", "tools/update-libs.js", "const list = [{ target: 'a.js' }];\nfor (const { target } of list) join(here, '../libs/', target)", "src/a.js", false},
		{"rollup output", "rollup.config.js", "export default { input: 'src/main.js', output: [{ format: 'iife', file: 'static/app.js' }] }", "static/app.js", true},
		{"rollup input", "rollup.config.js", "export default { input: 'src/main.js', output: { file: 'static/app.js' } }", "src/main.js", false},
		{"in-place edit", "scripts/update-version.js", "const source = fs.readFileSync('src/version.js', 'utf8');\nfs.writeFileSync('src/version.js', source.replace(a, b))", "src/version.js", false},
		{"in-place edit through a constant", "scripts/update-version.js", "const target = 'src/version.js';\nfs.writeFileSync(target, fs.readFileSync(target, 'utf8').replace(a, b))", "src/version.js", false},
		{"packaging copy", "bundle/build.mjs", "import { list } from './unpack.mjs';\nfs.copyFileSync(path.join(here, 'unpack.mjs'), path.join(stage, 'unpack.mjs'))", "bundle/unpack.mjs", false},
		{"bare name in an unknown folder", "bundle/build.mjs", "fs.writeFileSync(path.join(stage, 'entry.mjs'), code)", "bundle/entry.mjs", false},
		{"command output", "package.json", `{"scripts":{"types":"openapi-tool api.yaml -o src/api.ts"}}`, "src/api.ts", true},
		{"command redirect", "web/package.json", `{"scripts":{"types":"node make.js > src/api.ts"}}`, "web/src/api.ts", true},
		{"command input", "package.json", `{"scripts":{"start":"node src/api.ts --port 1"}}`, "src/api.ts", false},
		{"ordinary module", "src/server.js", "fs.writeFileSync('src/icons.ts', data)", "src/icons.ts", false},
		{"test of a generator", "test/generate-icons.test.js", "writeFile(path.join(root, 'src/icons.ts'), 'x')", "src/icons.ts", false},
		{"scratch folder", "scripts/generate-icons.js", "writeFile(path.join(tmpDir, 'src/icons.ts'), 'x')", "src/icons.ts", false},
		{"itself", "scripts/generate-icons.js", "const output = 'scripts/generate-icons.js'", "scripts/generate-icons.js", false},
		{"same name elsewhere", "scripts/generate-icons.js", "fs.writeFileSync('src/icons.ts', icons)", "admin/icons.ts", false},
	} {
		written := findWrittenFiles([]string{"README.md", test.producer, test.file}, func(file string) string {
			if file == test.producer {
				return test.text
			}
			return ""
		})
		if got := written.include(test.file); got != test.want {
			t.Errorf("%s: got %v", test.name, got)
		}
	}
}
