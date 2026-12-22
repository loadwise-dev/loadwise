package maintanalysis

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestBabelJsxRequiresReactInScope(t *testing.T) {
	classicPreset := `module.exports = { presets: ['@babel/preset-env', '@babel/preset-react'] };`
	cases := []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{"no config", map[string]string{}, false},
		{"string preset in a script", map[string]string{"/r/babel.config.js": classicPreset}, true},
		{"array preset without runtime", map[string]string{"/r/babel.config.js": `module.exports = { presets: [['@babel/preset-react', { development: true }]] };`}, true},
		{"automatic runtime", map[string]string{"/r/babel.config.js": `module.exports = { presets: [['@babel/preset-react', { runtime: 'automatic' }]] };`}, false},
		{"computed runtime", map[string]string{"/r/babel.config.js": `module.exports = { presets: [['@babel/preset-react', { runtime: mode }]] };`}, true},
		{"spread options", map[string]string{"/r/babel.config.js": `module.exports = { presets: [['@babel/preset-react', { ...shared }]] };`}, true},
		{"computed option name", map[string]string{"/r/babel.config.js": `module.exports = { presets: [['@babel/preset-react', { [option]: 'automatic' }]] };`}, true},
		{"computed list name", map[string]string{"/r/babel.config.js": `module.exports = { [list]: ['react'], presets: ['next/babel'] };`}, false},
		{"computed name in a manifest", map[string]string{"/r/package.json": `{[key]: 1, "babel": {"presets": ["@babel/preset-react"]}}`}, true},
		{"preset in env", map[string]string{"/r/babel.config.json": `{"env": {"test": {"presets": ["@babel/react"]}}}`}, true},
		{"json with comments", map[string]string{"/r/.babelrc": "{\n// classic\n\"presets\": [\"react\",],\n}"}, true},
		{"package.json key", map[string]string{"/r/package.json": `{"babel": {"presets": ["@babel/preset-react"]}}`}, true},
		{"unrelated preset", map[string]string{"/r/babel.config.js": `module.exports = { presets: ['next/babel'] };`}, false},
		{"plugins only", map[string]string{"/r/babel.config.js": `module.exports = () => ({ plugins: [['babel-plugin-react-compiler', options]] });`}, false},
		{"config built elsewhere", map[string]string{"/r/babel.config.js": `module.exports = require('../babel.base');`}, true},
		{"local preset", map[string]string{"/r/.babelrc": `{"presets": ["./tools/preset"]}`}, true},
		{"react alias is not a preset", map[string]string{"/r/babel.config.js": `module.exports = { plugins: [['module-resolver', { alias: ['react'] }]] };`}, false},
		{"Babel 8 installed", map[string]string{"/r/babel.config.js": classicPreset, "/r/node_modules/@babel/preset-react/package.json": `{"version": "8.0.1"}`}, false},
		{"Babel 8 declared", map[string]string{"/r/babel.config.js": classicPreset, "/r/package.json": `{"devDependencies": {"@babel/preset-react": "^8.0.0"}}`}, false},
		{"babelrc of another package", map[string]string{"/r/.babelrc": `{"presets": ["@babel/preset-react"]}`, "/r/app/package.json": `{}`}, false},
		{"project-wide config above the package", map[string]string{"/r/babel.config.js": classicPreset, "/r/app/package.json": `{}`}, true},
		{"nearer config wins", map[string]string{"/r/babel.config.js": classicPreset, "/r/app/.babelrc": `{"presets": [["@babel/preset-react", {"runtime": "automatic"}]]}`}, false},
		{"Vite builds it", map[string]string{"/r/babel.config.js": classicPreset, "/r/app/vite.config.ts": `export default { plugins: [react()] };`, "/r/app/package.json": `{}`}, false},
		{"Vite running Babel", map[string]string{"/r/babel.config.js": classicPreset, "/r/app/vite.config.ts": `export default { plugins: [react({ babel: { babelrc: true } })] };`}, true},
		{"Jest runs Babel beside Vite", map[string]string{"/r/babel.config.js": classicPreset, "/r/app/vite.config.ts": `export default {};`, "/r/app/package.json": `{"devDependencies": {"jest": "29"}}`}, true},
		{"config above the repository", map[string]string{"/babel.config.js": classicPreset, "/r/.git/HEAD": "ref"}, false},
	}
	for _, testCase := range cases {
		files := map[string]string{"/r/app/src/view.tsx": ""}
		for name, text := range testCase.files {
			files[name] = text
		}
		got := (&BabelJsx{}).RequiresReactInScope(vfstest.FromMap(files, true), "/r/app/src/view.tsx")
		if got != testCase.want {
			t.Errorf("%s: got %t, want %t", testCase.name, got, testCase.want)
		}
	}
}
