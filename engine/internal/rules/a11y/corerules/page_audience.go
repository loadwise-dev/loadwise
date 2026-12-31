package corerules

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// The rules about what a page presents. The rules about controls people operate keep their own judgement.
var presentationRules = map[string]bool{
	"a11y-button-missing-name":        true,
	"a11y-clickable-non-interactive":  true,
	"a11y-heading-level-skipped":      true,
	"a11y-html-invalid-lang":          true,
	"a11y-html-missing-lang":          true,
	"a11y-iframe-missing-title":       true,
	"a11y-img-missing-alt":            true,
	"a11y-input-missing-autocomplete": true,
	"a11y-invalid-aria":               true,
	"a11y-link-text-not-descriptive":  true,
	"a11y-media-autoplay":             true,
	"a11y-missing-form-label":         true,
	"a11y-svg-image-missing-name":     true,
	"a11y-viewport-zoom-disabled":     true,
}

type pageAudienceKey struct{}

// pageAudienceReason says why nobody who uses the product sees this file, or "".
func pageAudienceReason(context *RuleContext) string {
	return context.Document.Memo(pageAudienceKey{}, func() any {
		if reason := reportcontext.DemonstrationReason(projectPath(context)); reason != "" {
			return reason
		}
		if reason := writtenByToolReason(context.Document, projectPath(context)); reason != "" {
			return reason
		}
		if reason := copiedPageReason(context); reason != "" {
			return reason
		}
		if reason := developmentPageReason(context); reason != "" {
			return reason
		}
		if backgroundDocument(context.Document) {
			return "A comment says this page runs in the background, where nobody sees it."
		}
		return drawnToImageReason(context)
	}).(string)
}

func markPageAudience(context *RuleContext, result *rule.Finding) {
	if !presentationRules[result.RuleID()] || result.String("contextualReason") != "" {
		return
	}
	if reason := pageAudienceReason(context); reason != "" {
		result.Set("contextualReason", reason)
	}
}

var backgroundComment = regexp.MustCompile(`(?i)^\s*(?:<!doctype[^>]*>\s*)?<!--[^>]*\b(?:background|hidden|offscreen|headless) (?:window|page|document)\b`)

func backgroundDocument(document *template.MarkupDocument) bool {
	return document.StandaloneHtml && backgroundComment.MatchString(document.Text[:min(exportHeaderBytes, len(document.Text))])
}
