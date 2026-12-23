package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestMailSettingsRecipient(t *testing.T) {
	const form = `<form ng-submit="saveEmailSettings()"><div>
        <input type="email" ng-model="testEmailAddress">
        <span><button type="button" ng-click="sendTestEmail()">Send</button></span>
    </div></form>`
	for _, scenario := range []struct {
		name, original, replacement string
		contextual                  bool
	}{
		{"send test", "", "", true},
		{"other settings", "saveEmailSettings()", "updateSmtpSettings()", true},
		{"no action", `ng-click="sendTestEmail()"`, "", false},
		{"own address", "testEmailAddress", "userEmailAddress", false},
		{"similar model", "testEmailAddress", "testEmailAddressForLogin", false},
		{"unrelated action", "sendTestEmail()", "saveProfile()", false},
		{"confirmation", "sendTestEmail()", "sendTestEmailConfirmation()", false},
		{"different group", "<span>", "</div><div><span>", false},
		{"other form", `type="email"`, `type="email" form="profile"`, false},
		{"submitting button", `type="button"`, `type="submit"`, false},
		{"sign up", "saveEmailSettings()", "registerAccount()", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			source := strings.Replace(form, scenario.original, scenario.replacement, 1) + `<form id="profile"></form>`
			for _, dialect := range []template.TemplateDialect{template.DialectHTML, template.DialectAngular} {
				document := template.TemplateDocument("mail.html", source, dialect, nil)
				requireControlContext(t, document, "a11y-input-missing-autocomplete", scenario.contextual)
			}
		})
	}
}

func TestSwitchFormCheckbox(t *testing.T) {
	const source = `const control = <button role="switch" aria-checked={enabled} onClick={toggle} {...props}>
        <span/>
        {name && <input type="checkbox" name={name} value={value} checked={enabled}
            required={required} disabled={disabled} onChange={() => {}}
            style={{ position: 'absolute', pointerEvents: 'none', opacity: 0, margin: 0, width: 1, height: 1, }}
            tabIndex={-1}/>}
    </button>`
	for _, scenario := range []struct {
		name, original, replacement string
		contextual                  bool
	}{
		{"shared switch state", "", "", true},
		{"independent state", " checked={enabled}", " checked={enabledOther}", false},
		{"literal checked", " checked={enabled}", ` checked="enabled"`, false},
		{"literal switch", "aria-checked={enabled}", `aria-checked="enabled"`, false},
		{"later override", "opacity: 0", "opacity: 0, opacity: 1", false},
		{"empty name", "name={name}", `name=""`, false},
		{"separate button", `role="switch"`, `role="button"`, false},
		{"visible", "opacity: 0", "opacity: 1", false},
		{"style comment", "opacity: 0", "/* opacity: 0 */ opacity: 1", false},
		{"focusable", "tabIndex={-1}", "tabIndex={0}", false},
		{"clickable", "pointerEvents: 'none'", "pointerEvents: 'auto'", false},
		{"dynamic style", "opacity: 0", "opacity: 0, ...overrides", false},
		{"missing name", "name={name}", "", false},
		{"independent change", "() => {}", "save", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			text := strings.Replace(source, scenario.original, scenario.replacement, 1)
			file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/control.tsx"}, text, core.ScriptKindTSX)
			requireControlContext(t, a11ycore.JSXDocument(file, "control.tsx"), "a11y-missing-form-label", scenario.contextual)
		})
	}
}

func requireControlContext(t *testing.T, document *template.MarkupDocument, ruleID string, contextual bool) {
	t.Helper()
	for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
		if finding.RuleID() == ruleID {
			if reason := finding.String("contextualReason"); (reason != "") != contextual {
				t.Errorf("got %s reason %q, want contextual %v", ruleID, reason, contextual)
			}
			return
		}
	}
	t.Fatalf("lost %s", ruleID)
}
