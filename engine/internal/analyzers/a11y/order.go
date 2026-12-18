package a11y

import "github.com/microsoft/typescript-go/loadwise/internal/rule"

// The hooks of the accessibility analyzer. lib/accessibility/analyze.ts has no node walk: it builds markup documents
// from the file, runs the markup rules over them, then runs two JSX-only passes over the findings. Each hook is one
// file-level step, in this order.
const (
	// HookDocuments builds the markup documents of the file. Its entries call AddDocument, in the order analyze.ts
	// concatenates the documents in: the JSX document, then the inline Angular templates.
	HookDocuments rule.Hook = "a11y.documents"
	// HookMarkup runs the markup rules over the documents (`documents.flatMap((document) => checkMarkup(document))`).
	// Its entries read the documents with Documents and emit the findings.
	HookMarkup rule.Hook = "a11y.markup"
	// HookFrameViewport runs after the findings' related locations were pointed at the file, for files that may hold
	// JSX. It maps the findings recorded so far (`contextualizeFrameViewports(findings, sourceFile, program)`): read
	// them with context.Findings and replace them with context.SetFindings.
	HookFrameViewport rule.Hook = "a11y.frame-viewport"
	// HookFrameSpread runs after HookFrameViewport, for files that may hold JSX, and emits the findings
	// (`findings.push(...frameSpreadFindings(program, sourceFile))`).
	HookFrameSpread rule.Hook = "a11y.frame-spread"
)

// order lists the entry names of each hook in the order analyze.ts calls them. A name is the module path below
// lib/accessibility, `#`, and the function analyze.ts imports from it.
//
// Guards of analyze.ts: jsxDocument runs only when HasJsx (mayHoldJsx), inlineAngularTemplates only when
// HasAngularComponent, and the two frame passes only when HasJsx. analyzeFile returns early, before any hook, for
// declaration files, vendored or minified files and test sources, and when neither guard holds. Entries port these
// as their Guard, with HasJsx and HasAngularComponent.
var order = map[rule.Hook][]string{
	HookDocuments: {
		"jsx-elements#jsxDocument",              // guard: HasJsx
		"angular-inline#inlineAngularTemplates", // guard: HasAngularComponent
	},
	HookMarkup: {
		"rules#checkMarkup",
	},
	HookFrameViewport: {
		"frame-viewport#contextualizeFrameViewports", // guard: HasJsx
	},
	HookFrameSpread: {
		"frame-spread-analysis#frameSpreadFindings", // guard: HasJsx
	},
}
