package finish

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
)

// Cases of test/accessibility/email-autocomplete.test.ts.

const emailField = `<input type="email" id="email" name="email" aria-label="Email"`

func stringified(value jsv.Value) string {
	written, _ := jsv.Stringify(value, 0)
	return written
}

func emailFix(t *testing.T, directory, name, text string) *jsv.Object {
	t.Helper()
	file := filepath.Join(directory, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	env := testEnv(directory)
	if runtime.GOOS != "windows" {
		env.Path = nodepath.Posix
	}
	position := max(strings.Index(strings.ToLower(text), "<input"), 0)
	before := text[:position]
	finding := jsv.NewObject()
	finding.Set("file", file)
	finding.Set("line", float64(strings.Count(before, "\n")+1))
	finding.Set("column", float64(position-strings.LastIndex(before, "\n")))
	finding.Set("ruleId", "a11y-input-missing-autocomplete")
	finding.Set("message", "")
	registry := source.BuildersWith(env.SourceBuilderOptions())
	return sitefix.BuildFix(finding, env.Loader(), registry, false, sitefix.NewComments())
}

func TestEmailAutocompleteFixUsesNativeSpellingAndRequiresReview(t *testing.T) {
	directory := t.TempDir()
	for _, test := range []struct{ name, source, tag, attribute string }{
		{"profile.html", "<form>\r\n  " + strings.Replace(emailField, "<input", "<INPUT", 1) + "></form>", "<INPUT", "autocomplete"},
		{"profile.tsx", "const field = " + emailField + " />;", "<input", "autoComplete"},
	} {
		fix := emailFix(t, directory, test.name, test.source)
		if fix == nil {
			t.Fatalf("%s: no fix", test.name)
		}
		added := test.tag + " " + test.attribute + `="email"`
		written := stringified(fix)
		if !jsv.Truthy(fix.Get("requiresReview")) || !strings.Contains(fix.Str("note"), "own email address") {
			t.Errorf("%s: %s", test.name, written)
		}
		if again := stringified(emailFix(t, directory, test.name, test.source)); again != written {
			t.Errorf("%s: a second preview differs: %s", test.name, again)
		}
		if !strings.Contains(written, strings.ReplaceAll(added, `"`, `\"`)) {
			t.Errorf("%s: %s", test.name, written)
		}
		if fixed := strings.Replace(test.source, test.tag, added, 1); emailFix(t, directory, test.name, fixed) != nil {
			t.Errorf("%s: a fixed field gets a fix again", test.name)
		}
	}
}

func TestEmailAutocompleteKeepsUncertainFieldsForReview(t *testing.T) {
	input := emailField + ">"
	cases := [][2]string{
		{"form.html", "<form><h1>Invite a teammate</h1>" + input + "</form>"},
		{"profile.html", "<form><h2>Guardian details</h2>" + input + "</form>"},
		{"profile.tsx", "const registration = <form>Guardian details" + emailField + " /></form>;"},
		{"profile.html", `<form aria-label="Emergency contact">` + input + "</form>"},
		{"admin-search.html", input},
		{"pages/invite/index.html", input},
		{"profile.html", `<form role="search">` + input + "</form>"},
		{"profile.html", `<form autocomplete="off">` + input + "</form>"},
		{"profile.html", input + input},
		{"profile.html", strings.Replace(input, `type="email"`, `type="password"`, 1)},
		{"profile.html", strings.Replace(input, `id="email"`, `id="confirmation"`, 1)},
		{"profile.html", strings.Replace(input, `name="email"`, `name="account"`, 1)},
		{"profile.component.html", input},
		{"profile.html", input + "{{caption}}"},
		{"profile.html", `<script src="form.js"></script>` + input},
		{"profile.tsx", "const field = " + emailField + " {...props} />;"},
		{"profile.tsx", "const field = <form>{caption}" + emailField + " /></form>;"},
		{"profile.tsx", "const field = enabled && " + emailField + " />;"},
		{"profile.tsx", "const field = <Layout>" + emailField + " /></Layout>;"},
	}
	for _, attribute := range []string{`autocomplete="off"`, `autocomplete=""`, `value="existing"`, `form="outside"`,
		`aria-labelledby="caption"`, `type="password"`, `name="other"`, "multiple"} {
		cases = append(cases, [2]string{"profile.html", emailField + " " + attribute + ">"})
	}
	for _, test := range cases {
		if fix := emailFix(t, t.TempDir(), test[0], test[1]); fix != nil {
			t.Errorf("%s %s: %s", test[0], test[1], stringified(fix))
		}
	}
}
