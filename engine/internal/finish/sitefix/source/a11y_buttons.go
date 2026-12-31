package source

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const buttonTagOpening = "<button"

func isTagNameCharacter(character byte) bool {
	return character == '_' || character == '.' || character == ':' || character == '-' ||
		character >= '0' && character <= '9' || character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

func buttonTypeFix(input sitefix.Input) *sitefix.Result {
	// The button has a type to correct, and a second one beside it is an error.
	if message, _ := input.Finding.String("message"); strings.Contains(message, corerules.ReadAsSubmit) {
		return nil
	}
	line, lineOK := input.Finding.Int("line")
	column, columnOK := input.Finding.Int("column")
	if !lineOK || !columnOK {
		return nil
	}
	file, _ := input.Finding.Get("file").(string)
	if file != "" && template.JinjaHtmlFile.Test(file) {
		return nil
	}
	if input.File == nil {
		return nil
	}
	source := input.File.Text
	start, ok := offsetOf(source, line, column)
	if !ok || start < 0 || start+len(buttonTagOpening) > len(source) {
		return nil
	}
	opening := source[start : start+len(buttonTagOpening)]
	if htmlFile.Test(file) {
		if !strings.EqualFold(opening, buttonTagOpening) {
			return nil
		}
	} else if opening != buttonTagOpening {
		return nil
	}
	tagNameEnd := start + len(buttonTagOpening)
	if tagNameEnd < len(source) && isTagNameCharacter(source[tagNameEnd]) {
		return nil
	}
	// Inline Angular markup shares its surrounding TypeScript string's delimiter.
	attribute := ` type="button"`
	if input.Node != nil && input.File.Source != nil {
		if at := sitefix.Start(input.File.Source, input.Node); at < len(source) && source[at] == '"' {
			attribute = ` type='button'`
		}
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{{Start: tagNameEnd, End: tagNameEnd, NewText: attribute}},
		Note:           `type="button" stops the button from submitting its form; a button meant to submit the form needs type="submit" instead.`,
		RequiresReview: true,
	}
}
