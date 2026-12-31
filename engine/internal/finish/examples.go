package finish

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/ruledata"
)

// ExampleFor is the lookup attachExample makes for an editor language id.
func ExampleFor(ruleID, languageID, message string) (data.Example, bool) {
	found := ruledata.SourceExample(ruleID, languageID, message)
	if found == nil {
		return data.Example{}, false
	}
	optional := func(text string) *string {
		if text == "" {
			return nil
		}
		return &text
	}
	return data.Example{Language: found.Language, Code: found.Code, Before: optional(found.Before),
		Note: optional(found.Note), Inline: optional(found.Inline), Review: optional(found.Review)}, true
}

// AttachExample is performance/cli/finding-text attachExample: a finding in a file of a known language gets the
// rule's generic example, unless it already has one.
func (e *Env) AttachExample(finding *jsv.Object) {
	if jsv.Truthy(finding.Get("example")) {
		return
	}
	file, ok := finding.Get("file").(string)
	if !ok {
		return
	}
	extension := strings.ToLower(strings.TrimPrefix(e.Path.Extname(file), "."))
	languageID, known := data.Get().Examples.ExampleLanguages[extension]
	if !known || languageID == "" {
		return
	}
	message, _ := finding.Get("message").(string)
	example, found := ExampleFor(finding.Str("ruleId"), languageID, message)
	if !found {
		return
	}
	attached := jsv.NewObject()
	attached.Set("language", example.Language)
	attached.Set("code", example.Code)
	note := example.Note
	if note == nil {
		note = example.Review
	}
	if note != nil && *note != "" {
		attached.Set("note", *note)
	}
	finding.Set("example", attached)
}
