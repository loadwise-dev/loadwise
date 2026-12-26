package a11ycore

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/a11y"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func init() {
	rule.Register(rule.Entry{
		Hook:  a11y.HookFrameViewport,
		Name:  "frame-viewport#contextualizeFrameViewports",
		Unit:  unitID,
		Rules: []string{"a11y-viewport-zoom-disabled"},
		Guard: a11y.HasJsx,
		File: func(context *rule.Context) {
			coreautofocus.ContextualizeFrameViewportsWithChecker(context.Findings(), context.File, context.Program.TS, context.Checker)
		},
	})
	rule.Register(rule.Entry{
		Hook:  a11y.HookFrameViewport,
		Name:  "command-icons#contextualizeCommandIcons",
		Unit:  unitID,
		Rules: []string{"a11y-svg-image-missing-name"},
		Guard: a11y.HasJsx,
		File: func(context *rule.Context) {
			coreautofocus.ContextualizeCommandIcons(context.Findings(), context.File, context.Checker)
		},
	})
	rule.RegisterDirect(
		rule.Direct{Checker: "a11y", Unit: unitID, Entry: "jsxDocument + checkMarkup", Run: checkJSX},
		rule.Direct{Checker: "a11y", Unit: unitID, Entry: "templateDocument + checkMarkup", Run: checkTemplate},
	)
}

func checkJSX(call *rule.DirectCall) ([]*rule.Finding, error) {
	if call.Context == nil {
		return nil, rule.Unsupported("missing JSX source file")
	}
	document := jsxDocument(call.Context.File, call.OriginalTarget, call.Context.Checker, nil)
	return corerules.CheckMarkupInFileSystem(call.Scan.FS, document), nil
}

func checkTemplate(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, ok := call.Files[call.Target]
	if !ok {
		return nil, rule.Unsupported("missing markup source file")
	}
	var dialect template.TemplateDialect
	if json.Unmarshal(call.Compiler["dialect"], &dialect) != nil {
		return nil, rule.Unsupported("missing template dialect")
	}
	options := &template.TemplateDocumentOptions{}
	if start, ok := call.Compiler["start"]; ok && json.Unmarshal(start, &options.Start) != nil {
		return nil, rule.Unsupported("invalid template start")
	}
	if end, ok := call.Compiler["end"]; ok && json.Unmarshal(end, &options.End) != nil {
		return nil, rule.Unsupported("invalid template end")
	}
	// The exporter records JavaScript string offsets. The tokenizer consumes UTF-8 byte offsets.
	options.Start = tsx.ByteOffset(text, options.Start)
	if options.End != nil {
		*options.End = tsx.ByteOffset(text, *options.End)
	}
	document := template.TemplateDocument(call.OriginalTarget, text, dialect, options)
	return corerules.CheckMarkupInFileSystem(call.Scan.FS, document), nil
}
