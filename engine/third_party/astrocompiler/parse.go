// Package astrocompiler wraps the vendored @astrojs/compiler parser so Loadwise
// parses .astro components in pure Go with the same `{ ast, diagnostics }` JSON
// shape as lib/accessibility/engine-markup.ts (`parse(source, { position: true })`).
package astrocompiler

import (
	"encoding/json"
	"fmt"
	"strings"

	astro "github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/handler"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/loc"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/printer"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/t"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/transform"
)

type diagnosticLocation struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Length int    `json:"length"`
}

type diagnosticMessage struct {
	Severity int                 `json:"severity"`
	Code     int                 `json:"code"`
	Location *diagnosticLocation `json:"location,omitempty"`
	Hint     string              `json:"hint"`
	Text     string              `json:"text"`
}

type parsedDocument struct {
	AST         json.RawMessage     `json:"ast"`
	Diagnostics []diagnosticMessage `json:"diagnostics"`
}

func convertDiagnostics(in []loc.DiagnosticMessage) []diagnosticMessage {
	out := make([]diagnosticMessage, len(in))
	for i, d := range in {
		var l *diagnosticLocation
		if d.Location != nil {
			l = &diagnosticLocation{
				File:   d.Location.File,
				Line:   d.Location.Line,
				Column: d.Location.Column,
				Length: d.Location.Length,
			}
		}
		out[i] = diagnosticMessage{
			Severity: d.Severity,
			Code:     d.Code,
			Location: l,
			Hint:     d.Hint,
			Text:     d.Text,
		}
	}
	return out
}

// ParseDocument parses source as an .astro document with positions enabled and
// returns JSON matching `{ ast, diagnostics }` from @astrojs/compiler/sync.
func ParseDocument(_, source string) (out json.RawMessage, err error) {
	defer func() {
		if r := recover(); r != nil {
			out = nil
			err = fmt.Errorf("astro compiler panicked: %v", r)
		}
	}()
	const filename = "<stdin>"
	parseOptions := t.ParseOptions{
		Filename: filename,
		Position: true,
	}
	transformOptions := transform.TransformOptions{
		Filename:           filename,
		NormalizedFilename: filename,
		InternalURL:        "astro/runtime/server/index.js",
		Scope:              "xxxxxx",
	}
	h := handler.NewHandler(source, filename)
	doc, parseErr := astro.ParseWithOptions(
		strings.NewReader(source),
		astro.ParseOptionWithHandler(h),
		astro.ParseOptionEnableLiteral(true),
	)
	if parseErr != nil {
		h.AppendError(parseErr)
	}
	printed := printer.PrintToJSON(source, doc, parseOptions)
	// Match astro-wasm.go: run transformations after printing to collect diagnostics.
	transform.Transform(doc, transformOptions, h)

	payload := parsedDocument{
		AST:         json.RawMessage(printed.Output),
		Diagnostics: convertDiagnostics(h.Diagnostics()),
	}
	return json.Marshal(payload)
}
