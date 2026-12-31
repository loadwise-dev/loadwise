// Package a11y is the accessibility analyzer: the accessibility pass of the shared source scan over JSX and inline
// Angular templates in program files. Markup files outside the program (.html, .vue, .svelte) are read in Node.
package a11y

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

const pillar = "accessibility"

func init() {
	rule.RegisterAnalyzer(rule.Analyzer{Pillar: pillar, AnalyzeFile: analyzeFile, Order: order})
}

var (
	jsxExtension      = regexp.MustCompile(`(?i)\.[jt]sx$`)
	inlineTemplateKey = regexp.MustCompile(`\btemplate\b`)
	// TypeScript parses every JavaScript file with JSX enabled, so React projects may keep components in `.js` files.
	javaScriptExtension = regexp.MustCompile(`(?i)\.[cm]?js$`)
)

// WithoutSourceList represents adapters that expose individual files but no project AST list.
// A frame spread needs that list to trace callers across modules.
var WithoutSourceList = rule.NewKey[bool]("a11y.without-source-list")

var (
	hasJsx              = rule.NewKey[bool]("a11y.has-jsx")
	hasAngularComponent = rule.NewKey[bool]("a11y.has-angular-component")
	documents           = rule.NewKey[*[]any]("a11y.documents")
)

// HasJsx is `hasJsx` of analyzeFile: mayHoldJsx(sourceFile). The text test keeps JavaScript files without any closing
// tag from paying for a JSX walk.
func HasJsx(context *rule.Context) bool {
	return hasJsx.InFile(context, func() bool {
		fileName := context.FileName()
		if context.File.ScriptKind == core.ScriptKindTSX || jsxExtension.MatchString(fileName) {
			return true
		}
		return javaScriptExtension.MatchString(fileName) &&
			(strings.Contains(context.Text, "</") || strings.Contains(context.Text, "/>")) &&
			context.File.AsNode().SubtreeFacts()&ast.SubtreeContainsJsx != 0
	})
}

// HasAngularComponent is `hasAngularComponent` of analyzeFile.
func HasAngularComponent(context *rule.Context) bool {
	return hasAngularComponent.InFile(context, func() bool {
		// Component may be imported under an alias, and template may be quoted.
		return strings.Contains(context.Text, "@angular/core") && inlineTemplateKey.MatchString(context.Text)
	})
}

// RelativeFile is `file` of analyzeFile: relativeToProject(sourceFile.fileName) with backslashes turned into slashes,
// which is what the project-relative name already is.
func RelativeFile(context *rule.Context) string {
	return analyzers.RelativeToProject(context)
}

// AddDocument appends a markup document of the file, as the array literal of analyzeFile does.
// TODO(O-a11y-core): type the document as the markup document type of that unit once it exists.
func AddDocument(context *rule.Context, document any) {
	list := documents.InFile(context, func() *[]any { return &[]any{} })
	*list = append(*list, document)
}

// Documents returns the markup documents of the file, in order.
func Documents(context *rule.Context) []any {
	return *documents.InFile(context, func() *[]any { return &[]any{} })
}

// relatedLocations rewrites `finding.related` as `finding.related.map((location) => ({ ...location, file }))`. Markup
// references are always within this document. Frame witnesses added later may cross files.
func relatedLocations(finding *rule.Finding, fileName string) {
	related, ok := finding.Get("related")
	if !ok {
		return
	}
	locations, valid := related.([]*rule.Object)
	if !valid {
		panic("a11y: invalid related locations")
	}
	mapped := make([]*rule.Object, len(locations))
	for index, location := range locations {
		mapped[index] = location.Clone().Set("file", fileName)
	}
	finding.Set("related", mapped)
}

func analyzeFile(context *rule.Context) {
	fileName := context.FileName()
	if context.File.IsDeclarationFile || analyzers.IsVendoredMinified(context) || analyzers.IsTestSourceIn(context, fileName) {
		return
	}
	jsx := HasJsx(context)
	if !jsx && !HasAngularComponent(context) {
		return
	}
	context.RunFile(HookDocuments)
	context.RunFile(HookMarkup)
	for _, finding := range context.Findings() {
		relatedLocations(finding, fileName)
	}
	if jsx {
		context.RunFile(HookFrameViewport)
		if !WithoutSourceList.InScan(context.Scan, func() bool { return false }) {
			context.RunFile(HookFrameSpread)
		}
	}
	hasReviewComments := reportcontext.HasReviewMarkers(context.Text)
	for _, finding := range context.Findings() {
		// `{ ...finding, file: sourceFile.fileName, ...(reason && { contextualReason: reason }) }`
		finding.Set("file", fileName)
		if !hasReviewComments {
			continue
		}
		line := finding.Line()
		if _, hasLine := finding.Get("line"); !hasLine {
			line = 1
		}
		if reason := analyzers.ReviewedReason(context, line-1, finding.RuleID()); reason != "" {
			finding.Set("contextualReason", reason)
		}
	}
}
