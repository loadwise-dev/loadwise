package maintanalysis

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestWebpackReactPresetLeavesBabelJestTestsAlone(t *testing.T) {
	const dependencies = `{"devDependencies":{"jest":"29","babel-jest":"29","@babel/preset-react":"^7"}}`
	const transform = `module.exports = {moduleFileExtensions:['js','node'], transform: {'^.+\\.(js|jsx)$': 'babel-jest'}, transformIgnorePatterns: ['node_modules/(?!(react|@babel)/)']}`
	for _, sample := range []struct {
		file, manifest, config string
		want                   babelRuntime
	}{
		{"__tests__/Example.js", dependencies, transform, babelAutomatic},
		{"src/Example.test.js", dependencies, transform, babelAutomatic},
		{"src/Example.test.js", dependencies, `module.exports = {transform: {'[':'babel-jest'}}`, babelClassic},
		{"src/Example.test.js", dependencies, `module.exports = {transform: {'^(?!.*vendor).+[.]js$':'babel-jest'}}`, babelAutomatic},
		{"src/Example.test.jsx", dependencies, transform, babelClassic},
		{"src/Example.spec.jsx", dependencies, "", babelAutomatic},
		{"src/Example.js", dependencies, transform, babelClassic},
		{"src/tests/Example.js", dependencies, transform, babelClassic},
		{"src/Example.test.js", "{}", "", babelClassic},
		{"src/Example.test.js", dependencies, `module.exports = {transform: {}}`, babelClassic},
		{"src/Example.test.js", dependencies, `module.exports = {transform: {'[.]tsx$':'babel-jest'}}`, babelClassic},
		{"src/Example.test.js", dependencies, `module.exports = {testMatch: ['**/*.spec.js']}`, babelClassic},
		{"src/Example.test.js", dependencies, `module.exports = {transformIgnorePatterns:['src/']}`, babelClassic},
	} {
		files := map[string]string{
			"/r/.babelrc":          `{"presets":[["@babel/preset-react",{"runtime":"automatic"}]]}`,
			"/r/package.json":      sample.manifest,
			"/r/webpack.config.js": `module.exports={module:{rules:[{test:/\.jsx?$/,loader:'babel-loader',options:{presets:['@babel/preset-react']}}]}}`,
			"/r/" + sample.file:    "",
		}
		if sample.config != "" {
			files["/r/jest.config.js"] = sample.config
		}
		if got := (&BabelJsx{}).settingsFor(vfstest.FromMap(files, true), "/r/"+sample.file).runtime; got != sample.want {
			t.Errorf("%s with %q: runtime %d, want %d", sample.file, sample.config, got, sample.want)
		}
	}
}

func TestWebpackReactPresetCanOverrideAutomaticRuntime(t *testing.T) {
	const automatic = `{"presets":[["@babel/preset-react",{"runtime":"automatic"}]]}`
	const classic = `loader: "babel-loader", options: {presets: ["@babel/preset-react", "@babel/preset-env"]}`
	const jsx = `test: /\.jsx?$/, `
	for _, sample := range []struct {
		name, rule, major string
		want              babelRuntime
	}{
		{"classic loader", jsx + "exclude: [deps], use: {" + classic + "}", "7", babelClassic},
		{"case insensitive", `test: /\.JSX?$/i, ` + classic, "7", babelClassic},
		{"lookahead", `test: /^(?!.*vendor).*\.jsx?$/, ` + classic, "7", babelClassic},
		{"stateful test", `test: /\.jsx?$/g, ` + classic, "7", babelAutomatic},
		{"other extension", `test: /\.tsx?$/, ` + classic, "7", babelAutomatic},
		{"restricted directory", jsx + "include: elsewhere, " + classic, "7", babelAutomatic},
		{"excluded sources", jsx + "exclude: /src/, " + classic, "7", babelAutomatic},
		{"custom JSX factory", jsx + `loader:"babel-loader", options:{presets:[["@babel/preset-react", {pragma: "h"}]]}`, "7", babelAutomatic},
		{"automatic loader", jsx + `use: [{loader:"babel-loader", options:` + automatic + "}]", "7", babelAutomatic},
		{"automatic by default", jsx + classic, "8", babelAutomatic},
		{"no loader options", jsx + `loader:"babel-loader"`, "7", babelAutomatic},
		{"unrelated loader", jsx + `loader:"custom", options:{presets:["@babel/preset-react"]}`, "7", babelAutomatic},
	} {
		files := vfstest.FromMap(map[string]string{
			"/r/package.json":      `{"devDependencies":{"@babel/preset-react":"^` + sample.major + `.0.0"}}`,
			"/r/.babelrc":          automatic,
			"/r/webpack.config.js": "const deps = path.resolve(__dirname, 'node_modules'); module.exports = () => ({module: {rules: [{" + sample.rule + "}]}});",
			"/r/src/page.jsx":      "",
		}, true)
		if got := (&BabelJsx{}).settingsFor(files, "/r/src/page.jsx").runtime; got != sample.want {
			t.Errorf("%s: runtime %d, want %d", sample.name, got, sample.want)
		}
	}
}
