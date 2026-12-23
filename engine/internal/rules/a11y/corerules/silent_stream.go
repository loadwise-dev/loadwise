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
var audioWord = regexp.MustCompile(`(?i)audio`)

// mediaAutoplay adds to the shared rule what the file's own script tells about a camera preview.
func mediaAutoplay(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	findings := coreautofocus.MediaAutoplay(element, context)
	for _, result := range findings {
		if result.String("contextualReason") == "" && previewsSilentCamera(element, context.Document) {
			result.Set("contextualReason", "The script of this file asks for a camera stream without sound, which this video appears to preview.")
		}
	}
	return findings
}

// A video that a script feeds, in a file that asks for a camera and never mentions audio, has no sound to play.
func previewsSilentCamera(element *template.MarkupElement, document *template.MarkupDocument) bool {
	scriptFed := slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		name := strings.ToLower(strings.TrimLeft(attribute.Name, ":."))
		return name == "srcobject" || name == "ref" || name == "bind:this"
	})
	return element.TagName == "video" && scriptFed && !template.HasAttribute(element, "src") && len(element.Children) == 0 &&
		userMediaRequest.MatchString(document.Text) && !audioWord.MatchString(document.Text)
}
