package tsconfig

import "testing"

func TestGeneratedConfigsAreThoseInDotFolders(t *testing.T) {
	for _, testCase := range []struct {
		from, missing string
		generated     bool
		hint          string
	}{
		{"/repo/app", "/repo/app/.wxt/tsconfig.json", true, "Run `wxt prepare` for full coverage."},
		{"/repo/app", "/repo/.nuxt/tsconfig.json", true, "Run `nuxi prepare` for full coverage."},
		{"/home/.nuxt/repo", "/home/.nuxt/repo/.svelte-kit/tsconfig.json", true, "Run `svelte-kit sync` for full coverage."},
		{`C:\.svelte-kit\repo`, `C:\.svelte-kit\repo\.nuxt\types\tsconfig.json`, true, "Run `nuxi prepare` for full coverage."},
		{"/repo", "./.nuxt/../.astro/types/tsconfig.json", true, "Run `astro sync` for full coverage."},
		{"/repo/app", "/repo/app/.other/tsconfig.json", true, unknownGeneratorHint},
		{"/repo/app", "./.other/tsconfig", true, unknownGeneratorHint},
		{"/repo/app", "/repo/app/configs/tsconfig.json", false, ""},
		{"/repo/app", "/repo/app/.tsconfig.base.json", false, ""},
		{"/repo/app", "/repo/app/.config/tsconfig.json", false, ""},
		// A dot-folder the whole project lies in says nothing.
		{"/home/.work/repo", "/home/.work/tsconfig.missing.json", false, ""},
		{"/home/.nuxt/repo", "/home/.nuxt/repo/base.json", false, ""},
		{"/repo/app", "./.nuxt/../base", false, ""},
		{"/repo/app", "./.other/../base", false, ""},
	} {
		if got := IsGenerated(testCase.from, testCase.missing); got != testCase.generated {
			t.Errorf("IsGenerated(%q, %q) = %v", testCase.from, testCase.missing, got)
		}
		if testCase.generated && GeneratedHint(testCase.missing) != testCase.hint {
			t.Errorf("GeneratedHint(%q) = %q", testCase.missing, GeneratedHint(testCase.missing))
		}
	}
	if hint := GeneratedHint("@org/tsconfig/base.json"); hint != "" {
		t.Errorf("an uninstalled package got the hint %q", hint)
	}
}

func TestMissingExtendsClassifiesTheResolvedTarget(t *testing.T) {
	const config = "/project/tsconfig.json"
	host := mapHost{files: map[string]string{
		config: `{"extends":["./.nuxt/../base","./.nuxt/../base.json"],"files":["main.ts"]}`,
	}}
	parsed, err := Parse(config, host)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.LostBases()) != 2 || HasMissingPackageBase(parsed.Errors) {
		t.Fatalf("missing user configs must not be treated as generated: %v", parsed.Errors)
	}
	if got := parsed.Errors[0].Text; got != "File './.nuxt/../base' not found." {
		t.Fatalf("diagnostic lost the original specifier: %q", got)
	}
}

func TestMissingBasesKeepApostrophesAndDistinctGeneratorHints(t *testing.T) {
	const root = "/project/owner's/app/"
	const config = root + "tsconfig.json"
	host := mapHost{files: map[string]string{
		config: `{"extends":["./.nuxt/tsconfig.json","./.svelte-kit/tsconfig","@org/base"],"files":["main.ts"]}`,
	}}
	parsed, err := Parse(config, host)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		root + ".nuxt/tsconfig.json":       "Run `nuxi prepare` for full coverage.",
		root + ".svelte-kit/tsconfig.json": "Run `svelte-kit sync` for full coverage.",
		"@org/base":                        "",
	}
	for _, diagnostic := range parsed.Errors {
		base, missing := MissingPackageBase(diagnostic)
		hint, known := expected[base]
		if !missing || !known || GeneratedHint(base) != hint {
			t.Fatalf("unexpected base %q for %q", base, diagnostic.Text)
		}
		delete(expected, base)
	}
	if len(expected) != 0 {
		t.Fatalf("missing diagnostics for %v", expected)
	}
}
