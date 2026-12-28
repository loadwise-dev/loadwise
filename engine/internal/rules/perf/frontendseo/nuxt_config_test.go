package frontendseo

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestNuxtTomlValues(t *testing.T) {
	config := parseSimpleToml(`# comments are removed outside quotes
srcDir = "s\u0072c"
modules = [
 "pkg,#", # trailing comma
 ["@nuxtjs\u002Fseo", { x = true, y = 0x1_F }],
 invalid,
]
app.head = { title = "Site", 'a.b' = "c=d" }
numbers = [0b11, 0o17, -1_2.5e+1, inf, -nan, 1__2]
[[plugins]]
src = "~/plugins/title"
[plugins.options]
mode = 'client'
[[plugins]]
src = "~/plugins/second"
[__proto__]
ok = false
`)
	want := `{"srcDir":"src","modules":["pkg,#",["@nuxtjs/seo",{"x":true,"y":31}],null],"app":{"head":{"title":"Site","a.b":"c=d"}},"numbers":[3,15,-125,null,null,null],"plugins":[{"src":"~/plugins/title","options":{"mode":"client"}},{"src":"~/plugins/second"}],"__proto__":{"ok":false}}`
	if got := jskit.JSONStringify(config); got != want {
		t.Fatalf("TOML config: got %s, want %s", got, want)
	}
}

func TestNuxtTomlMultiline(t *testing.T) {
	if got := decodeTomlBasicString(`\uD83D\uDE42`, false); got != "🙂" {
		t.Fatalf("escaped surrogate pair: got %q", got)
	}
	raw := "title = \"\"\"\r\nfirst\\\r\n  second#x\r\n[third]\"\"\"\r\n" +
		"literal = '''\r\na,#\\n'''\r\n" +
		"name = \"\\U0001F642 \\U00110000\""
	want := `{"title":"firstsecond#x\n[third]","literal":"a,#\\n","name":"🙂 \\U00110000"}`
	if got := jskit.JSONStringify(parseSimpleToml(raw)); got != want {
		t.Fatalf("multiline TOML: got %s, want %s", got, want)
	}
}

func TestInvalidNuxtYAML(t *testing.T) {
	for _, text := range []string{"ssr: [", "ssr: true\nssr: false", "- ssr: true", "cycle: &self {value: *self}", "cycle: &self [*self]"} {
		if parsed := parseConfigObject("/project/nuxt.config.yaml", text); parsed != nil {
			t.Errorf("accepted invalid Nuxt config %q", text)
		}
	}
}

func TestNuxtConfigLayers(t *testing.T) {
	for _, test := range []struct {
		ext, text string
		want      ast.Kind
		unknown   bool
	}{
		{"ts", `export default defineNuxtConfig({ssr:true,$production:{ssr:true},$env:{production:{ssr:false}}})`, ast.KindFalseKeyword, false},
		{"mjs", `const ssr=true; export default {ssr,envName:"dev",$dev:{ssr:false}}`, ast.KindFalseKeyword, false},
		{"jsonc", "{\n// comment\n\"ssr\":false,}", ast.KindFalseKeyword, false},
		{"json5", `{ssr:true, $production:{ssr:false}}`, ast.KindFalseKeyword, false},
		{"toml", "ssr = false", ast.KindFalseKeyword, false},
		{"yaml", "ssr: true\nsettings: &options {ssr: false}\n$production: *options", ast.KindFalseKeyword, false},
		{"yml", "modules: [one, {two: 2}]\nssr: false", ast.KindFalseKeyword, false},
		{"toml", "numbers = [1e900]\nssr = false", ast.KindFalseKeyword, false},
		{"cjs", `module.exports={ssr:true}; module.exports.ssr=false; exports.default={ssr:true}`, ast.KindFalseKeyword, false},
		{"cjs", `module.exports={ssr:true}; module.exports.ssr=false; module.exports[key]=value`, ast.KindUnknown, true},
		{"cjs", `module.exports={ssr:true}; Object.assign(module.exports,options); module['exports'].ssr=false`, ast.KindUnknown, true},
		{"cjs", `exports.default={ssr:true}; exports.default.ssr=false; exports.default.ssr ||= true`, ast.KindUnknown, true},
		{"cjs", `module.exports={ssr:true}; module.exports.ssr=false; module.exports={ssr:true}`, ast.KindTrueKeyword, false},
		{"ts", `const $production={ssr:false}; export default {$production}; function other($production){delete $production.ssr}`, ast.KindFalseKeyword, false},
		{"ts", `const $production={ssr:false}; export default {$production}; Object.assign($production,options)`, ast.KindUnknown, true},
	} {
		parsed := parseConfigObject("/project/nuxt.config."+test.ext, test.text)
		if parsed == nil {
			t.Errorf("did not parse %s", test.text)
			continue
		}
		value, unknown := envOverrideExpression(parsed.config, []string{"ssr"}, parsed.sourceFile)
		kind := ast.KindUnknown
		if value != nil {
			kind = value.Kind
		}
		if kind != test.want || unknown != test.unknown {
			t.Errorf("%s: got %v (unknown %v), want %v (unknown %v)", test.text, kind, unknown, test.want, test.unknown)
		}
	}
}
