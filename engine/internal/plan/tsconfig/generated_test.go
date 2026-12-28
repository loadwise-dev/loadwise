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
		{"/repo/app", "/repo/app/.other/tsconfig.json", true, unknownGeneratorHint},
		{"/repo/app", "./.other/tsconfig", true, unknownGeneratorHint},
		{"/repo/app", "/repo/app/configs/tsconfig.json", false, ""},
		{"/repo/app", "/repo/app/.tsconfig.base.json", false, ""},
		{"/repo/app", "/repo/app/.config/tsconfig.json", false, ""},
		// A dot-folder the whole project lies in says nothing.
		{"/home/.work/repo", "/home/.work/tsconfig.missing.json", false, ""},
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
