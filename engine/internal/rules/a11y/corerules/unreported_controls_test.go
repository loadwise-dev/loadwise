package corerules

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// outcomeOf is "shown", the contextual reason of a finding kept out of the default view, or "none".
func outcomeOf(file string, source string, ruleID string) string {
	document := template.TemplateDocument(file, source, template.DialectHTML, nil)
	files := vfstest.FromMap(map[string]string{
		"/r/angular.json":   `{"i18n": {"locales": {}}, "options": {"index": "src/index.html", "localize": true}}`,
		"/r/src/index.html": source,
	}, true)
	for _, finding := range CheckMarkupInFileSystem(files, document) {
		if finding.RuleID() == ruleID {
			if reason := finding.String("contextualReason"); reason != "" {
				return reason
			}
			return "shown"
		}
	}
	return "none"
}

func TestUndisplayedFilePickersNeedNoLabel(t *testing.T) {
	for source, want := range map[string]string{
		`<form class="hidden"><input name="ids[]" value="1"><input type="file"></form>`:            "none",
		`<form class="hidden md:flex"><input name="ids[]" value="1"><input type="file"></form>`:    "shown",
		`<form class="hidden"><input name="username"></form>`:                                      "shown",
		`<style>.other{color:blue}</style><input type="file" style="display:none">`:                "Inline styles hide this file input. Check whether a stylesheet makes it visible and whether its trigger has an accessible name.",
		`<style>.other{color:blue}</style><input type="file" style="display:none; display:block">`: "shown",
		`<input type="file" class="hidden">`:                                                       "none",
		`<style></style><input type="file" hidden>`:                                                "none",
		`<input type="file">`:                                  "shown",
		`<input type="file" class="hidden md:block">`:          "shown",
		`<input type="file" class="sr-only">`:                  "shown",
		`<input type="text" class="hidden">`:                   "shown",
		`<input type="file" class="d-none d-md-inline-block">`: "shown",
	} {
		if got := outcomeOf("page.html", source, "a11y-missing-form-label"); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}

func TestPagesVisitorsDoNotOpenAreContextual(t *testing.T) {
	for file, wantShown := range map[string]bool{
		"index.html": true, "public/contest.html": true, "docs/latest.html": true,
		"standalone/test-embed.html": false, "e2e/harness.html": false, "test.html": false,
		"assets/libs/pyodide/console.html": false, "vendor/page.html": false,
		"server/email-templates/welcome.html": true, "core/mail/templates/invite.html": true, "test/mail/welcome.html": false,
		"/r/src/index.html": false,
	} {
		got := outcomeOf(file, `<html><body>Hi</body></html>`, "a11y-html-missing-lang")
		if got == "none" || (got == "shown") != wantShown {
			t.Errorf("%s: %s", file, got)
		}
	}
}

func TestEveryRuleKnowsThePagesVisitorsDoNotOpen(t *testing.T) {
	const page = `<html lang="en"><head><meta name="viewport" content="user-scalable=no"></head><body><img src="a.png"></body></html>`
	for _, ruleID := range []string{"a11y-viewport-zoom-disabled", "a11y-img-missing-alt"} {
		for file, wantShown := range map[string]bool{
			"standalone/test-embed.html": false, "test/fixtures/card.html": false,
			"public/index.html": true, "server/mail/templates/welcome.html": true,
		} {
			got := outcomeOf(file, page, ruleID)
			if got == "none" || (got == "shown") != wantShown {
				t.Errorf("%s in %s: %s", ruleID, file, got)
			}
		}
	}
}

func TestInvitationEmailFieldsAreContextual(t *testing.T) {
	email := `<input type="email" name="inviteEmail">`
	for _, testCase := range []struct {
		file, source string
		wantShown    bool
	}{
		{"team.html", email, false},
		{"InviteMembers.html", `<input type="email">`, false},
		{"profile.html", `<input type="email">`, true},
		{"accept.html", email + `<input type="password" autocomplete="new-password">`, true},
		{"invite.html", `<input type="text" name="firstName">`, false},
	} {
		got := outcomeOf(testCase.file, testCase.source, "a11y-input-missing-autocomplete")
		if got == "none" || (got == "shown") != testCase.wantShown {
			t.Errorf("%s %s: %s", testCase.file, testCase.source, got)
		}
	}
}

func TestAutoplayOfAScriptFedVideoIsContextual(t *testing.T) {
	for source, wantShown := range map[string]bool{
		`<video ref="preview" autoplay></video>`:                         false,
		`<video ref="preview" autoplay><track kind="captions"></video>`:  false,
		`<video autoplay></video>`:                                       true,
		`<video ref="preview" autoplay src="intro.mp4"></video>`:         true,
		`<video ref="preview" autoplay><source src="intro.mp4"></video>`: true,
		`<audio ref="preview" autoplay></audio>`:                         true,
	} {
		got := outcomeOf("page.html", source, "a11y-media-autoplay")
		if got == "none" || (got == "shown") != wantShown {
			t.Errorf("%s: %s", source, got)
		}
	}
}
