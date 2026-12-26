package secexposure

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestTheCorsOriginFixAnchorsAndEscapesOnlyAnUnambiguousPattern(t *testing.T) {
	for _, test := range []struct{ before, after string }{
		{`/example\.com$/`, ""},
		{`/example.com/`, ""},
		{`/https:\/\/app.example.com/`, `/https:\/\/app\.example\.com$/`},
		{`/^https:\/\/app\.example\.com(:\d+)?/i`, `/^https:\/\/app\.example\.com(:\d+)?$/i`},
		{`/^https:\/\/.*example\.com$/`, ""},
		{`/a\.example\.com$|b\.example\.com$/`, ""},
		{`/^https:\/\/app\.example\.com.*/`, ""},
	} {
		got, offered := fixedRegexLiteral(test.before)
		if offered != (test.after != "") || got != test.after {
			t.Errorf("fixedRegexLiteral(%s) = %q, %v; want %q", test.before, got, offered, test.after)
		}
	}
}

func TestTheCorsOriginBuilderWithholdsAHostOnlyPattern(t *testing.T) {
	project := sourcetest.NewProject(t, Builders(), map[string]string{
		"a.js": `const allowed = /https:\/\/app.example.com/;`,
		"b.js": `const allowed = /example\.com$/;`,
	})
	fix := project.Build(t, "cors-origin-regex-unanchored", "a.js", `/https`)
	if fix == nil || !fix.RequiresReview || len(fix.Edits) != 1 || fix.Edits[0].NewText != `/https:\/\/app\.example\.com$/` {
		t.Errorf("fix = %+v", fix)
	}
	if fix := project.Build(t, "cors-origin-regex-unanchored", "b.js", `/example`); fix != nil {
		t.Errorf("a host-only pattern is edited: %+v", fix)
	}
}
