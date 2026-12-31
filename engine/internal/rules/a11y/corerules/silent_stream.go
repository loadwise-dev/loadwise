package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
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
		if result.String("contextualReason") != "" {
			continue
		}
		script := context.Document.Text + "\n" + coreautofocus.ComponentScript(context)
		if hasScriptedPlayback(element, script) {
			result.Set("contextualReason", "The script of this component starts, pauses or feeds this player. Check that playback starts on request and that people can stop it.")
		} else if reason := sourcelessPlayerReason(element, context); reason != "" {
			result.Set("contextualReason", reason)
		} else if !isScriptFed(element, context.Document) && !feedsOnlyVideo(element, script, context.Document) {
			continue
		} else if previewsSilentCamera(script) {
			result.Set("contextualReason", "The script of this component asks for a camera stream without sound, which this video appears to preview.")
		} else if mutedFromCode.MatchString(script) {
			result.Set("contextualReason", "The script of this component mutes the video it feeds.")
		}
	}
	return findings
}

var playbackCall = regexp.MustCompile(`\.(?:play|pause)\(\s*\)|\b(?:toggle|stop|pause)Play(?:back|ing)?\b`)
var streamAssignment = regexp.MustCompile(`\.srcObject\s*=[^=]`)

// hasScriptedPlayback: a script holds the player and runs it, so whether it starts by itself is not decided in the
// markup. An audio element without a source stays silent until a script hands it a stream.
func hasScriptedPlayback(element *template.MarkupElement, script string) bool {
	isHeld := slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return attribute.Name == "id" || attribute.Name == "ref" || attribute.Name == "bind:this"
	})
	if !isHeld {
		return false
	}
	// A source written in the markup plays as soon as the page loads, whatever the script does later.
	if source := template.AttributeNamed(element, "src"); source != nil {
		return source.Value.Kind == dynamicValueKind && playbackCall.MatchString(script)
	}
	return element.TagName == "audio" && len(element.Children) == 0 && streamAssignment.MatchString(script)
}

// A video that a script feeds has no source of its own in the markup.
func isScriptFed(element *template.MarkupElement, document *template.MarkupDocument) bool {
	scriptFed := slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		name := strings.ToLower(strings.TrimLeft(attribute.Name, ":."))
		return name == "srcobject" || name == "ref" || name == "bind:this"
	}) || templateReference.MatchString(openingTag.FindString(template.TextFrom(document, element.Line, element.Column)))
	return element.TagName == "video" && scriptFed && !template.HasAttribute(element, "src") && len(element.Children) == 0
}

var audioTurnedOff = regexp.MustCompile(`\baudio\s*:\s*false\b`)

// The script also receives streams from other people, whose sound no request here turns off.
var remoteStream = regexp.MustCompile(`(?i)peer|remote|\bontrack\b`)

// A script that asks for a camera and never asks for audio has no sound to play.
func previewsSilentCamera(script string) bool {
	return !remoteStream.MatchString(script) && userMediaRequest.MatchString(script) && !audioWord.MatchString(audioTurnedOff.ReplaceAllString(script, ""))
}
