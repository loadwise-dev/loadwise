package corerules

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var userMediaRequest = regexp.MustCompile(`(?i)UserMedia\s*\(`)
var openingTag = regexp.MustCompile(`^<(?:[^"'<>]|"[^"]*"|'[^']*')+>`)
var audioWord = regexp.MustCompile(`(?i)audio`)
var mutedFromCode = regexp.MustCompile(`(?i)video\w*(?:\??\.(?:current|value|nativeElement))?\??\.muted\s*=\s*true\b`)

// mediaAutoplay adds to the shared rule what the file's own script tells about a camera preview.
func mediaAutoplay(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	findings := coreautofocus.MediaAutoplay(element, context)
	for _, result := range findings {
		if result.String("contextualReason") != "" || !isScriptFed(element, context.Document) {
			continue
		}
		script := context.Document.Text + "\n" + coreautofocus.ComponentScript(context)
		if previewsSilentCamera(script) {
			result.Set("contextualReason", "The script of this component asks for a camera stream without sound, which this video appears to preview.")
		} else if mutedFromCode.MatchString(script) {
			result.Set("contextualReason", "The script of this component mutes the video it feeds.")
		}
	}
	return findings
}

// A video that a script feeds has no source of its own in the markup.
func isScriptFed(element *template.MarkupElement, document *template.MarkupDocument) bool {
	scriptFed := slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		name := strings.ToLower(strings.TrimLeft(attribute.Name, ":."))
		return name == "srcobject" || name == "ref" || name == "bind:this"
	}) || templateReference.MatchString(openingTag.FindString(template.TextFrom(document, element.Line, element.Column)))
	return element.TagName == "video" && scriptFed && !template.HasAttribute(element, "src") && len(element.Children) == 0
}

// A script that asks for a camera and never mentions audio has no sound to play.
func previewsSilentCamera(script string) bool {
	return userMediaRequest.MatchString(script) && !audioWord.MatchString(script)
}
