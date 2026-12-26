package corerules

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// WCAG 1.3.5 covers only fields about the person filling in the form. A field
// with nothing to say whose details it asks for is still reported: most such
// fields are the visitor's.

// These name a thing or a person other than the visitor on any page.
var otherThingWords = regexp.MustCompile(`\b(?:(?:add|create|edit) (?:a |an )?(?:new )?user|(?:another|this) user|recipients?|invites|invitations|devices?|segments?|smtp|test e ?mail|search (?:input|box|field|bar)|selected|editing|edited)\b`)

// These name a section or a role. The visitor can hold the role: a storefront's
// customer registers, and a member edits their own profile.
var roleWords = regexp.MustCompile(`\b(?:admin|admins|administrator|users|members?|teams?|customers?|tenants?|subscribers?|staff|employees?)\b`)

// Somebody who accepts an invitation, often by choosing a password, gives their
// own details, so these words do not count there.
var invitationWords = regexp.MustCompile(`\b(?:invite[ds]?|invitations?|inviting)\b`)

var acceptingWords = regexp.MustCompile(`\b(?:accept|join)\b`)

// Settings alone say nothing: most settings are one's own.
var settingsWords = regexp.MustCompile(`\bsettings\b`)
var serverWords = regexp.MustCompile(`\bserver\b`)

// People sign in and recover access on admin pages too.
var selfServiceWords = regexp.MustCompile(`\b(?:log ?in|sign ?in|sign ?up|forgot|reset password|password reset|change (?:e ?mail|password)|my (?:account|profile))\b`)

// First-run setup creates the installer's own account.
var firstRunWords = regexp.MustCompile(`\b(?:set ?up|install|onboarding|first run)\b`)

// Pages where visitors enter or keep their own details, unless an
// administrator is managing other people's.
var ownPageWords = regexp.MustCompile(`\b(?:register|registration|check ?out|profile|account)\b`)
var administratorWords = regexp.MustCompile(`\b(?:admin|admins|administrator)\b`)
var managedPeopleWords = regexp.MustCompile(`\b(?:users|members?|customers?|tenants?|subscribers?|staff|employees?)\b`)

// A field that says "your email" outranks the words of the page around it.
var addressesVisitor = regexp.MustCompile(`\b(?:your|my) (?:e ?mail|name|phone|number|address)\b`)

// An example address such as `recipient@example.com` shows the format, not whose address it is.
var sampleAddress = regexp.MustCompile(`\S+@\S+`)

// `editingOther ? "Their email" : "Your email"` serves both cases, so the name of the condition decides neither.
var choiceCondition = regexp.MustCompile(`!?[\w$][\w$.]*\s*\?\s*[^.?\s]`)

var fieldAttributes = []string{"id", "name", "placeholder", "aria-label", "formcontrolname", "value"}
var formAttributes = []string{"id", "name", "action", "onsubmit", "onngsubmit"}

// The text of headings, legends, titles and buttons says what a form is for.
var formTitles = regexp.MustCompile(`(?is)<(?:h[1-6]|legend|title|button)\b[^<>]*>([^<]{1,120})<|type=["']submit["'][^<>]*\svalue=["']([^"']{1,60})["']`)
var markupTags = regexp.MustCompile(`<[^<>]*>?`)

// A translation key such as `users.form.email` names where the text lives, not whom it is about.
var translationNamespace = regexp.MustCompile(`(?:[\w-]+\.)+`)

const (
	titleLines = 10
	labelLines = 4
)

func somebodyElsesFieldReason(element *template.MarkupElement, context *RuleContext) string {
	if reason := autocompleteElsewhereReason(element, context); reason != "" {
		return reason
	}
	document := context.Document
	form := enclosingForm(context.Ancestors)
	path := words(projectPath(context))
	field := words(choiceCondition.ReplaceAllString(sampleAddress.ReplaceAllString(writtenAttributes(document, element, fieldAttributes), ""), " "))
	owner := ""
	if form != nil {
		owner = words(writtenAttributes(document, form, formAttributes))
	}
	if addressesVisitor.MatchString(field) || selfServiceWords.MatchString(path) || selfServiceWords.MatchString(owner) {
		return ""
	}
	nearby := words(nearbyText(document, element, form))
	texts := []string{path, field, owner, nearby}
	accepting := passwordInput.Test(document.Text) || acceptingWords.MatchString(owner) || acceptingWords.MatchString(nearby)
	if anyMatch(otherThingWords, texts...) ||
		!accepting && anyMatch(invitationWords, field, owner, nearby) ||
		anyMatch(settingsWords, texts...) && anyMatch(serverWords, texts...) ||
		anyMatch(roleWords, texts...) && !ownPage(path, owner, nearby) {
		return "This form appears to manage details of another person, record or device. Check whether the field asks about the visitor before enabling autocomplete."
	}
	return ""
}

func ownPage(path, owner, nearby string) bool {
	if anyMatch(firstRunWords, path, owner, nearby) {
		return true
	}
	managing := anyMatch(administratorWords, path, owner) && anyMatch(managedPeopleWords, path, owner)
	return !managing && anyMatch(ownPageWords, path, owner)
}

func anyMatch(pattern *regexp.Regexp, texts ...string) bool {
	return slices.ContainsFunc(texts, pattern.MatchString)
}

func enclosingForm(ancestors []*template.MarkupElement) *template.MarkupElement {
	for index := len(ancestors) - 1; index >= 0; index-- {
		if ancestors[index].TagName == "form" {
			return ancestors[index]
		}
	}
	return nil
}

// nearbyText is the visible text above the field and the titles of its form, or
// of the surrounding lines when it has none.
func nearbyText(document *template.MarkupDocument, element, form *template.MarkupElement) string {
	firstLine := element.Line
	if form != nil {
		firstLine = form.Line
	}
	firstLine = max(1, firstLine-titleLines)
	lines := strings.Split(template.TextFrom(document, firstLine, 1), "\n")
	field := min(element.Line-firstLine, len(lines)-1)
	end := min(field+titleLines, len(lines))
	if form != nil {
		for end = field + 1; end < len(lines) && !strings.Contains(lines[end-1], "</form>"); end++ {
		}
	}
	text := []string{markupTags.ReplaceAllString(strings.Join(lines[max(0, field-labelLines):field+1], " "), " ")}
	for _, title := range formTitles.FindAllStringSubmatch(strings.Join(lines[:end], "\n"), -1) {
		text = append(text, title[1], title[2])
	}
	return translationNamespace.ReplaceAllString(strings.Join(text, " "), "")
}

// projectPath leaves out the folders above the scanned project, such as a home directory under `Users`.
func projectPath(context *RuleContext) string {
	if context.FileSystem == nil {
		return context.Document.File
	}
	return strings.TrimPrefix(context.Document.File, system.CurrentDirectory(context.FileSystem))
}

func writtenAttributes(document *template.MarkupDocument, element *template.MarkupElement, names []string) string {
	var written []string
	for _, name := range names {
		if attribute := template.AttributeNamed(element, name); attribute != nil {
			written = append(written, attribute.Value.Text, attribute.Value.ValueField, attribute.HandlerText,
				template.WrittenValue(document, attribute))
		}
	}
	return strings.Join(written, " ")
}

// words splits identifiers as people read them: `SignUpForm` is "sign up form".
func words(text string) string {
	var split strings.Builder
	previous := ' '
	for _, character := range text {
		switch {
		case !unicode.IsLetter(character) && !unicode.IsDigit(character):
			character = ' '
		case unicode.IsUpper(character) && unicode.IsLower(previous):
			split.WriteByte(' ')
		}
		if character != ' ' || previous != ' ' {
			split.WriteRune(unicode.ToLower(character))
		}
		previous = character
	}
	return split.String()
}
