package coreboundary

import "testing"

func TestNormalizedStripsWhitespaceAndOptionalChaining(t *testing.T) {
	cases := map[string]string{
		"a ?. b":          "a.b",
		"a\u00a0.\n b":    "a.b",
		"x?.y?.[0]":       "x.y.[0]",
		"\ufeffa\u2028b ": "ab",
	}
	for input, want := range cases {
		if got := Normalized(input); got != want {
			t.Errorf("Normalized(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestPathHelpers(t *testing.T) {
	if got := pathDirname("/a/b/c.ts"); got != "/a/b" {
		t.Errorf("pathDirname = %q", got)
	}
	if got := pathDirname("c.ts"); got != "." {
		t.Errorf("pathDirname relative = %q", got)
	}
	if got := pathDirname("C:/x"); got != "C:/" {
		t.Errorf("pathDirname drive = %q", got)
	}
	if got := pathNormalize("/a/./b/../c"); got != "/a/c" {
		t.Errorf("pathNormalize = %q", got)
	}
	if got := pathNormalize("../a/../.."); got != "../.." {
		t.Errorf("pathNormalize relative = %q", got)
	}
	if got := pathJoin("/a/b", []string{"..", "c", ""}); got != "/a/c" {
		t.Errorf("pathJoin = %q", got)
	}
	if !pathIsAbsolute(`\a`) || pathIsAbsolute("a/b") {
		t.Errorf("pathIsAbsolute")
	}
}

func TestVerifiedFieldWalksParsedJson(t *testing.T) {
	manifest := map[string]any{
		"a": map[string]any{"b": []any{"x", "yz"}},
		"n": nil,
	}
	if value, ok := verifiedField(manifest, []string{"a", "b", "1", "length"}); !ok || value != float64(2) {
		t.Errorf("array string length = %v %v", value, ok)
	}
	if _, ok := verifiedField(manifest, []string{"a", "missing"}); ok {
		t.Errorf("missing member must be undefined")
	}
	if value, ok := verifiedField(manifest, []string{"n"}); !ok || value != nil {
		t.Errorf("JSON null is a defined nil")
	}
	if _, ok := verifiedField(manifest, []string{"n", "x"}); ok {
		t.Errorf("a member of null is undefined")
	}
	if _, ok := verifiedField(manifest, []string{"a", "b", "map"}); !ok {
		t.Errorf("an inherited array method is defined")
	}
}

func TestArrayIndex(t *testing.T) {
	for key, want := range map[string]bool{"0": true, "12": true, "01": false, "-1": false, "1.5": false, "": false} {
		if _, ok := arrayIndex(key); ok != want {
			t.Errorf("arrayIndex(%q) ok = %v, want %v", key, ok, want)
		}
	}
}

func TestKeyTestFunctionModule(t *testing.T) {
	for module, want := range map[string]bool{
		"lodash/has": true, "lodash-es/hasIn.js": true, "lodash.has": true, "lodash.hasin": true,
		"lodash/get": false, "lodash.hasIn": false, "xlodash/has": false,
	} {
		if keyTestFunctionModule.MatchString(module) != want {
			t.Errorf("keyTestFunctionModule(%q) != %v", module, want)
		}
	}
}

func TestReadViteEnvConfig(t *testing.T) {
	empty := ReadViteEnvConfig("")
	if empty == nil || len(empty.Prefixes) != 1 || empty.Prefixes[0] != "VITE_" || empty.DefinedNames.Len() != 0 {
		t.Fatalf("empty config = %+v", empty)
	}

	config := ReadViteEnvConfig(`
import { defineConfig } from 'vite';
export default defineConfig({
  envPrefix: ['VITE_', 'TAURI_ENV_*'],
  define: {
    'import.meta.env.A': '"a"',
    'import.meta.env.B': 'undefined',
    'import.meta.env.C': JSON.stringify('c'),
    'other': 1,
  },
});`)
	if config == nil {
		t.Fatal("config not read")
	}
	if len(config.Prefixes) != 2 || config.Prefixes[0] != "VITE_" || config.Prefixes[1] != "TAURI_ENV_" {
		t.Errorf("prefixes = %v", config.Prefixes)
	}
	if !config.DefinedNames.Has("A") || config.DefinedNames.Has("B") || !config.DefinedNames.Has("C") || config.DefinedNames.Len() != 2 {
		t.Errorf("defined names = %v", config.DefinedNames.Values())
	}

	if ReadViteEnvConfig(`export default { ...base };`) != nil && ReadViteEnvConfig(`export default { ...base };`).DefinedNames.Len() != 0 {
		t.Errorf("a spread config must not invent names")
	}
	if ReadViteEnvConfig(`export default { envPrefix: prefixes };`) != nil {
		t.Errorf("a computed prefix is unknown")
	}
	if ReadViteEnvConfig(`const x = 1;`) != nil {
		t.Errorf("a file without an export is unknown")
	}
	cjs := ReadViteEnvConfig(`module.exports = { envPrefix: 'APP_' };`)
	if cjs == nil || len(cjs.Prefixes) != 1 || cjs.Prefixes[0] != "APP_" {
		t.Errorf("commonjs config = %+v", cjs)
	}
}
