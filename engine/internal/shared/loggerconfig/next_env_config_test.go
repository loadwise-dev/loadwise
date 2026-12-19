package loggerconfig

import "testing"

// nextConfigCases are next.config files with the keys the TypeScript nextPublishedEnvKeys returned for them
// (recorded by running lib/shared/analysis/next-env-config.ts over the same files).
var nextConfigCases = []struct {
	name  string
	files map[string]string
	want  []string
}{
	{"intl", map[string]string{"/intl/next.config.mjs": "import createNextIntlPlugin from 'next-intl/plugin';\nconst withNextIntl = createNextIntlPlugin();\nconst config = { env: { A: 'a', B: process.env.REG ?? 'x' } };\nexport default withNextIntl(config);"}, []string{"A", "B"}},
	{"intlBad", map[string]string{"/intlBad/next.config.mjs": "import createNextIntlPlugin from 'next-intl/plugin';\nconst withNextIntl = createNextIntlPlugin();\nconst config = { env: { A: 'a' } };\nexport default withNextIntl(config, 2);"}, []string{}},
	{"satisfies", map[string]string{"/satisfies/next.config.ts": "import type { NextConfig } from 'next';\nexport default ({ env: { A: 'a', 'B-C': `tpl`, D: (process.env.X || 'y') as string } } satisfies NextConfig) as any;"}, []string{"A", "B-C", "D"}},
	{"spread", map[string]string{"/spread/next.config.js": "module.exports = { env: { A: 'a', ...other } };"}, []string{}},
	{"spreadTop", map[string]string{"/spreadTop/next.config.js": "module.exports = { ...base, env: { A: 'a' } };"}, []string{}},
	{"processElse", map[string]string{"/processElse/next.config.js": "console.log(process.argv);\nmodule.exports = { env: { A: 'a', B: process.env.Q || 'z' } };"}, []string{"A"}},
	{"moduleTwice", map[string]string{"/moduleTwice/next.config.js": "const module2 = 1; module.exports = { env: { A: 'a' } }; module.exports.x = 1;"}, []string{}},
	{"constLet", map[string]string{"/constLet/next.config.js": "let v = 'a'; const w = 'b'; const w2 = w; module.exports = { env: { V: v, W: w, W2: w2, S: 'x' } };"}, []string{"S"}},
	{"dupConst", map[string]string{"/dupConst/next.config.js": "const w = 'b'; var w = 'c'; module.exports = { env: { W: w } };"}, []string{}},
	{"bom", map[string]string{"/bom/next.config.js": "\ufeffmodule.exports = { env: { A: 'a' } };"}, []string{"A"}},
	{"mtsOnly", map[string]string{"/mtsOnly/next.config.mts": "export default { env: { A: 'a' } };"}, []string{}},
	{"jsdocCast", map[string]string{"/jsdocCast/next.config.js": "module.exports = /** @type {import('next').NextConfig} */ ({ env: { A: 'a', B: /** @type {string} */ ('b') } });"}, []string{"A", "B"}},
	{"jsdocConst", map[string]string{"/jsdocConst/next.config.js": "/** @type {import('next').NextConfig} */\nconst nextConfig = { env: { A: 'a' } };\nmodule.exports = nextConfig;"}, []string{"A"}},
	{"exportEquals", map[string]string{"/exportEquals/next.config.ts": "const c = { env: { A: 'a' } };\nexport default c;"}, []string{"A"}},
	{"idTwice", map[string]string{"/idTwice/next.config.ts": "const c = { env: { A: 'a' } };\nconsole.log(c);\nexport default c;"}, []string{}},
	{"envNotObj", map[string]string{"/envNotObj/next.config.js": "module.exports = { env: makeEnv() };"}, []string{}},
	{"envMethod", map[string]string{"/envMethod/next.config.js": "module.exports = { env: { A: 'a', b() { return 1; }, get c() { return 'c'; } } };"}, []string{"A"}},
	{"numericKey", map[string]string{"/numericKey/next.config.js": "module.exports = { env: { 1: 'a' } };"}, []string{}},
	{"reserved", map[string]string{"/reserved/next.config.js": "module.exports = { env: { NODE_X: 'a', __Y: 'b', next_runtime: 'c', NEXT_RUNTIMEX: 'd', Tokens: 'e', private_key: 'f', MY_PRIVATEKEY: 'g', OK: 'h' } };"}, []string{"NEXT_RUNTIMEX", "OK"}},
	{"optionalChain", map[string]string{"/optionalChain/next.config.js": "module.exports = { env: { A: process.env?.A || 'a', B: process['env'].B || 'b', C: process.env.C ?? 'c' } };"}, []string{}},
	{"turbopack", map[string]string{"/turbopack/next.config.js": "module.exports = { turbopack: {}, env: { A: 'a' } };"}, []string{}},
	{"parseErr", map[string]string{"/parseErr/next.config.js": "module.exports = { env: { A: 'a' } "}, []string{}},
	{"esmInJs", map[string]string{"/esmInJs/next.config.js": "export default { env: { A: 'a' } }"}, []string{"A"}},
	{"tsInJs", map[string]string{"/tsInJs/next.config.js": "const x: number = 1; module.exports = { env: { A: 'a' } };"}, []string{"A"}},
	{"two", map[string]string{"/two/next.config.js": "module.exports = { env: { A: 'a' } };", "/two/next.config.ts": "export default { env: { A: 'a' } }"}, []string{}},
	{"emptyConfig", map[string]string{"/emptyConfig/next.config.js": ""}, []string{}},
	{"exportEqualsTs", map[string]string{"/exportEqualsTs/next.config.ts": "export = { env: { A: 'a' } };"}, []string{}},
	{"twoExports", map[string]string{"/twoExports/next.config.js": "module.exports = { env: { A: 'a' } }; module.exports = { env: { B: 'b' } };"}, []string{}},
	{"callNoFactory", map[string]string{"/callNoFactory/next.config.js": "module.exports = wrap({ env: { A: 'a' } });"}, []string{}},
	{"tsCast", map[string]string{"/tsCast/next.config.ts": "export default <any>{ env: { A: 'a' } };"}, []string{"A"}},
}

func TestNextPublishedEnvKeysMatchesTypeScript(t *testing.T) {
	for _, testCase := range nextConfigCases {
		files := map[string]string{"/" + testCase.name + "/package.json": "{}"}
		for name, text := range testCase.files {
			files[name] = text
		}
		got := publishedKeys(t, files, "/"+testCase.name+"/page.tsx")
		if !equalStrings(got, testCase.want) {
			t.Errorf("%s: keys = %v, want %v", testCase.name, got, testCase.want)
		}
	}
}
