package coreautofocus

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// autofocus.go declares the same pattern.
var mediaRulesStylesheetToken = jsre.MustCompile(`(?:^|[\t\n\f\r ])stylesheet(?=$|[\t\n\f\r ])`, "i")
var inlineEventHandlerText = jsre.MustCompile(`\bon[a-z][a-z0-9]*\s*=`, "i")
var inlineEventHandlerName = jsre.MustCompile(`^on[a-z][a-z0-9]*$`, "")
var styleOrLinkTag = jsre.MustCompile(`<(?:style|link)(?=[\s/>])`, "i")
var scriptStyleLinkOrHandlerText = jsre.MustCompile(`<(?:script|style|link)(?=[\s/>])|\bon[a-z][\w-]*\s*=`, "i")

func HasInlineEventHandlers(document *template.MarkupDocument) bool {
	if !inlineEventHandlerText.Test(document.Text) {
		return false
	}
	for element := range template.Elements(document.Roots) {
		for _, attribute := range element.Attributes {
			if inlineEventHandlerName.Test(attribute.Name) && (attribute.Value.Kind == template.MarkupValueDynamic || jskit.Trim(attribute.Value.Text) != "") {
				return true
			}
		}
	}
	return false
}

func isStylesheetSource(element *template.MarkupElement) bool {
	if element.TagName == "style" {
		return true
	}
	if element.TagName != "link" {
		return false
	}
	attribute := template.AttributeNamed(element, "rel")
	if attribute == nil {
		return false
	}
	relation := attribute.Value
	// Attribute values retain character references, which could encode the stylesheet token.
	return relation.Kind == template.MarkupValueDynamic || mediaRulesStylesheetToken.Test(template.DecodeCharacterReferences(relation.Text, nil))
}

// HasDocumentStylesheet: the document holds a `<style>` element or a stylesheet link, whose `!important` rules can
// beat an inline style.
func HasDocumentStylesheet(document *template.MarkupDocument) bool {
	if document.ComponentStyles {
		return true
	}
	if !strings.Contains(document.Text, "<style>") && !styleOrLinkTag.Test(document.Text) {
		return false
	}
	for element := range template.Elements(document.Roots) {
		if isStylesheetSource(element) {
			return true
		}
	}
	return false
}

func HasPageScriptingOrStyles(document *template.MarkupDocument) bool {
	if !strings.Contains(document.Text, "<script>") && !scriptStyleLinkOrHandlerText.Test(document.Text) {
		return false
	}
	for element := range template.Elements(document.Roots) {
		if element.TagName == "script" || isStylesheetSource(element) {
			return true
		}
		for _, attribute := range element.Attributes {
			if strings.HasPrefix(attribute.Name, "on") && (attribute.Value.Kind == template.MarkupValueDynamic || jskit.Trim(attribute.Value.Text) != "") {
				return true
			}
		}
	}
	return false
}

// HTML boolean attributes are on by being present. The JSX translator omits falsy literal autoplay props and keeps
// computed values dynamic, so only statically enabled autoplay is reported.
func isSwitchedOn(element *template.MarkupElement, name string) bool {
	_, found := template.StaticAttributeText(element, name)
	return found
}

type attachesStreamKey struct{}

const controlledAutoplayReview = "Playback controls are present. Review whether the media should start by itself."

func uncertainMediaMarkup(element *template.MarkupElement) bool {
	if element.TagName == "noscript" || template.IsPossiblyHidden(element) || template.MayPreventTabFocus(element, nil) || element.IsConditional {
		return true
	}
	for _, attribute := range element.Attributes {
		if strings.HasPrefix(attribute.Name, "on") || attribute.Value.Kind == template.MarkupValueDynamic {
			return true
		}
	}
	return false
}

func hasStaticMediaSource(element *template.MarkupElement) bool {
	// A src attribute takes precedence over child sources, even when its URL is empty.
	if template.HasAttribute(element, "src") {
		source, _ := template.StaticAttributeText(element, "src")
		return jskit.Trim(source) != ""
	}
	for _, child := range element.Children {
		if child.TagName != "source" || uncertainMediaMarkup(child) {
			continue
		}
		if source, _ := template.StaticAttributeText(child, "src"); jskit.Trim(source) != "" {
			return true
		}
	}
	return false
}

func canReviewNativeMedia(element *template.MarkupElement, context *RuleContext) bool {
	if !context.StaticMediaDocument || uncertainMediaMarkup(element) {
		return false
	}
	for _, ancestor := range context.Ancestors {
		if uncertainMediaMarkup(ancestor) {
			return false
		}
	}
	return isSwitchedOn(element, "controls") && hasStaticMediaSource(element)
}

// MediaAutoplay is an ElementRule.
func MediaAutoplay(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors := context.Document, context.Ancestors
	if !element.IsIntrinsic || (element.TagName != "video" && element.TagName != "audio") {
		return []*rule.Finding{}
	}
	if element.HasSpreadAttributes || !isSwitchedOn(element, "autoplay") || template.HasAttribute(element, "muted") {
		return []*rule.Finding{}
	}
	// Visible controls let the user pause it, and a player opened on request starts on purpose. Controls on a media
	// element that is hidden are not there to use.
	hasUsableControls := template.HasAttribute(element, "controls") && !template.IsCertainlyHidden(element)
	if hasUsableControls {
		for _, ancestor := range ancestors {
			if template.IsCertainlyHidden(ancestor) {
				hasUsableControls = false
				break
			}
		}
	}
	if hasUsableControls {
		if !canReviewNativeMedia(element, context) {
			return []*rule.Finding{}
		}
		autoplayCount := 0
		for _, attribute := range element.Attributes {
			if attribute.Name == "autoplay" {
				autoplayCount++
			}
		}
		if autoplayCount != 1 {
			return []*rule.Finding{}
		}
		return []*rule.Finding{
			template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
				"a11y-media-autoplay",
				"This <"+element.TagName+"> starts playback automatically. Review whether the user should start playback with the supplied controls.",
			).Set("contextualReason", controlledAutoplayReview),
		}
	}
	result := template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
		"a11y-media-autoplay",
		"This <"+element.TagName+"> starts playing on its own with sound, which talks over screen readers and cannot be stopped easily. Remove autoplay, or add muted or visible controls.",
	)
	if element.PlaybackChoice {
		result.Set("contextualReason", "The script supplies the audio source and switches between play and pause. Check that playback starts on request and the controls are accessible.")
	} else if isScriptFedVideo(element, document) {
		result.Set("contextualReason", "Nothing in the markup gives this video a source; a script attaches one, such as a camera preview.")
	} else if isPeerCallVideo(element, context) {
		result.Set("contextualReason", "This looks like a live call with a muted local preview and an end-call control. Check that joining starts playback and leaving stops it.")
	}
	return []*rule.Finding{result}
}

var remoteVideoID = regexp.MustCompile(`(?:^|[-_])remote(?:$|[-_])`)
var endCallID = regexp.MustCompile(`(?i)(?:^|[-_])(?:end[-_]?call|hang[-_]?up)(?:$|[-_])`)

func isEndCallControl(control *template.MarkupElement) bool {
	id, _ := template.StaticAttributeText(control, "id")
	return (control.TagName == "button" || (control.TagName == "a" && template.IsStaticValue(control, "href", "#"))) &&
		endCallID.MatchString(id)
}

// A call window may receive both streams from a script outside this document.
// Require a matched pair of empty players and a reachable hang-up action in the same region.
func isPeerCallVideo(element *template.MarkupElement, context *RuleContext) bool {
	if context.MediaDocumentIds == nil || !emptyCallPlayer(element) {
		return false
	}
	id, _ := template.StaticAttributeText(element, "id")
	if !remoteVideoID.MatchString(id) || len(context.MediaDocumentIds[id]) != 1 {
		return false
	}
	preview := context.MediaDocumentIds[strings.Replace(id, "remote", "local", 1)]
	if len(preview) != 1 || !emptyCallPlayer(preview[0]) || !isSwitchedOn(preview[0], "muted") {
		return false
	}
	for index, region := range slices.Backward(context.Ancestors) {
		if region.TagName == "section" || region.TagName == "dialog" {
			return slices.Contains(template.WalkElements(region.Children), preview[0]) &&
				holdsOwnedControl(region, context.Ancestors[:index+1], isEndCallControl)
		}
	}
	return false
}

func emptyCallPlayer(element *template.MarkupElement) bool {
	return element.TagName == "video" && len(element.Children) == 0 &&
		(element.StaticText == nil || jskit.Trim(*element.StaticText) == "") &&
		isSwitchedOn(element, "autoplay") && !template.HasAttribute(element, "src") &&
		!template.HasAttribute(element, "srcobject") && !template.IsPossiblyHidden(element) && !styleMayHide(element)
}

// isScriptFedVideo: a video with no source in the markup that the markup hands to a script, or that has an id in a file
// whose script attaches a stream.
func isScriptFedVideo(element *template.MarkupElement, document *template.MarkupDocument) bool {
	attachesStream := document.Memo(attachesStreamKey{}, func() any {
		return strings.Contains(document.Text, ".srcObject =")
	}).(bool)
	scriptHandle := slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return attribute.Name == "ref" || attribute.Name == "bind:this" || strings.HasPrefix(attribute.Name, "#") ||
			(attribute.Name == "id" && attachesStream)
	})
	if !scriptHandle || element.TagName != "video" || template.HasAttribute(element, "src") || template.HasAttribute(element, "srcobject") {
		return false
	}
	for _, child := range element.Children {
		if !child.IsIntrinsic || child.TagName != "track" {
			return false
		}
	}
	return element.StaticText == nil || jskit.Trim(*element.StaticText) == ""
}

func maySupplyCaptions(child *template.MarkupElement) bool {
	if !child.IsIntrinsic || child.HasSpreadAttributes {
		return true
	}
	if child.TagName != "track" {
		return false
	}
	// Without a resource, a static track cannot load captions.
	source := template.AttributeNamed(child, "src")
	if source == nil || source.Value.Kind == template.MarkupValueStatic &&
		strings.Trim(template.DecodeCharacterReferences(source.Value.Text, nil), " \t\n\f\r") == "" {
		return false
	}
	// Missing kind defaults to subtitles. Invalid values default to metadata.
	kind, found := template.StaticAttributeText(child, "kind")
	if !found {
		return true
	}
	decoded := jskit.ToLowerCase(template.DecodeCharacterReferences(kind, nil))
	return decoded == "captions" || decoded == "subtitles"
}

// VideoCaptionsReview is an ElementRule.
func VideoCaptionsReview(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	if element.TagName != "video" || !canReviewNativeMedia(element, context) || template.HasAttribute(element, "muted") {
		return []*rule.Finding{}
	}
	for _, child := range element.Children {
		if maySupplyCaptions(child) {
			return []*rule.Finding{}
		}
	}
	document := context.Document
	return []*rule.Finding{
		template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
			"a11y-video-captions-review",
			"This video has no visible captions track. Review whether the media needs captions or already provides them.",
		).Set("contextualReason", "Static markup cannot establish whether the video has speech, is silent, or embeds captions."),
	}
}
