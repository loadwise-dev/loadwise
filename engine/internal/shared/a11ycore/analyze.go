// Port of lib/accessibility/analyze.ts.
package a11ycore

import (
	"encoding/json"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/a11y/coreautofocus"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/a11y/corerules"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
)

const unitID = "O-a11y-core"

var (
	jsxExtension = jsre.MustCompile(`\.[jt]sx$`, "i")
	// TypeScript parses every JavaScript file with JSX enabled, so React projects may keep components in `.js` files.
	javaScriptExtension = jsre.MustCompile(`\.[cm]?js$`, "i")
)

// The text test keeps JavaScript files without any closing tag from paying for a JSX walk.
func mayHoldJsx(sourceFile *ast.SourceFile) bool {
	if jsxExtension.Test(sourceFile.FileName()) {
		return true
	}
	text := sourceFile.Text()
	return javaScriptExtension.Test(sourceFile.FileName()) && (strings.Contains(text, "</") || strings.Contains(text, "/>"))
}

// componentElementsOf is `policy?.accessibility?.components`; nil when the policy does not carry the section. Only
// string values are kept: validateAccessibilityPolicy rejects any other value before a scan starts. Go-only helper.
func componentElementsOf(policy *rule.Policy) componentElements {
	if policy == nil {
		return nil
	}
	raw, hasAccessibility := policy.Data["accessibility"]
	if !hasAccessibility {
		return nil
	}
	var accessibility struct {
		Components map[string]any `json:"components"`
	}
	if json.Unmarshal(raw, &accessibility) != nil || accessibility.Components == nil {
		return nil
	}
	components := componentElements{}
	for name, element := range accessibility.Components {
		if text, isString := element.(string); isString {
			components[name] = text
		}
	}
	return components
}

// relatedLocationsIn is the loop of analyzeFile that rewrites `finding.related` as
// `finding.related.map((location) => ({ ...location, file }))`. Markup references are always within this document.
// Frame witnesses added later may cross files.
func relatedLocationsIn(finding *rule.Finding, fileName string) {
	related, hasRelated := finding.Get("related")
	if !hasRelated {
		return
	}
	switch locations := related.(type) {
	case []*rule.Object:
		mapped := make([]*rule.Object, len(locations))
		for index, location := range locations {
			mapped[index] = location.Clone().Set("file", fileName)
		}
		finding.Set("related", mapped)
	case []any:
		mapped := make([]any, len(locations))
		for index, location := range locations {
			object, isObject := location.(*rule.Object)
			if !isObject {
				// Every related location the markup rules build is a *rule.Object, as the TS object literal is.
				panic("a11ycore: a related location is not a *rule.Object")
			}
			mapped[index] = object.Clone().Set("file", fileName)
		}
		finding.Set("related", mapped)
	}
}

// The accessibility analyzer of the shared source pass: JSX and inline Angular templates in program files. Markup files
// outside the program (.html, .vue, .svelte) are read by template-file.ts.
// policy may be nil (TS: `policy?: RulePolicy`).
func AnalyzeFile(program *compiler.Program, sourceFile *ast.SourceFile, policy *rule.Policy) []*rule.Finding {
	trackedProgram := rule.ProgramOf(program)
	fileSystem := trackedProgram.FS
	if sourceFile.IsDeclarationFile ||
		sharedmisc.IsVendoredMinified(sourceFile.FileName()) ||
		sharedmisc.TestPathKindInProject(fileSystem, sourceFile.FileName(), nil) != sharedmisc.TestPathNone {
		return []*rule.Finding{}
	}
	hasJsx := mayHoldJsx(sourceFile)
	hasAngularComponent := strings.Contains(sourceFile.Text(), "@angular/core") && strings.Contains(sourceFile.Text(), "template")
	if !hasJsx && !hasAngularComponent {
		return []*rule.Finding{}
	}
	file := strings.Join(strings.Split(requestnode.RelativeToProject(fileSystem, sourceFile.FileName(), false), "\\"), "/")
	typeChecker := trackedProgram.Checker
	documents := []*template.MarkupDocument{}
	if hasJsx {
		documents = append(documents, jsxDocument(sourceFile, file, typeChecker, componentElementsOf(policy)))
	}
	if hasAngularComponent {
		documents = append(documents, inlineAngularTemplates(sourceFile, file, typeChecker)...)
	}
	findings := []*rule.Finding{}
	for _, document := range documents {
		findings = append(findings, corerules.CheckMarkup(document)...)
	}
	// Markup references are always within this document. Frame witnesses added later may cross files.
	for _, finding := range findings {
		relatedLocationsIn(finding, sourceFile.FileName())
	}
	if hasJsx {
		coreautofocus.ContextualizeFrameViewports(findings, sourceFile, program)
		findings = append(findings, corerules.FrameSpreadFindings(fileSystem, program, sourceFile)...)
	}
	hasReviewComments := false
	for _, marker := range requestnode.ReviewMarkers {
		if strings.Contains(sourceFile.Text(), marker) {
			hasReviewComments = true
			break
		}
	}
	for _, finding := range findings {
		// `{ ...finding, file: sourceFile.fileName, ...(reason && { contextualReason: reason }) }`
		finding.Set("file", sourceFile.FileName())
		if !hasReviewComments {
			continue
		}
		line := finding.Line()
		if _, hasLine := finding.Get("line"); !hasLine {
			line = 1
		}
		if reason := requestnode.ReviewedReason(sourceFile, line-1, finding.RuleID()); reason != "" {
			finding.Set("contextualReason", reason)
		}
	}
	return findings
}
