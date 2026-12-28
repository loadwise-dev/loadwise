package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestButtonNamedByAHostTooltip(t *testing.T) {
	const effect = `import { useRef, useEffect } from "react"; import { setIconAndTooltip } from "./helpers";
export function Button({ icon, label }) { const node = useRef(null);
useEffect(() => { if (node.current) { setIconAndTooltip(node.current, icon, label) } }, [icon, label]);
return <button ref={node} /> }`
	const callback = `import { setTooltip, setIcon } from "obsidian";
export function Button({ icon, label }) { return <button ref={(element) => { setIcon(element, icon); setTooltip(element, label) }} /> }`
	const iconOnly = `import { setIcon } from "obsidian";
export function Button({ icon }) { return <button ref={(element) => { setIcon(element, icon) }} /> }`
	const ownTooltip = `import { setTooltip } from "./tips";
export function Button({ label }) { return <button ref={(element) => { setTooltip(element, label) }} /> }`
	const helper = `import { setIcon, setTooltip } from "obsidian";
export const setIconAndTooltip = (element, icon, tooltip) => { setIcon(element, icon); setTooltip(element, tooltip) }`
	const iconHelper = `import { setIcon } from "obsidian";
export const setIconAndTooltip = (element, icon, tooltip) => { setIcon(element, icon) }`
	const conditional = `import { setTooltip } from "obsidian";
export function Button({ label, quiet }) { return <button ref={(element) => { if (quiet) return; setTooltip(element, label) }} /> }`
	const guarded = `import { setTooltip } from "obsidian";
export function Button({ label }) { return <button ref={(element) => { if (!element) return; setTooltip(element, label) }} /> }`
	const blank = `import { setTooltip } from "obsidian";
export function Button() { return <button ref={(element) => { setTooltip(element, "") }} /> }`
	const hoverHelper = `import { setTooltip } from "obsidian";
export const setIconAndTooltip = (element, icon, tooltip) => { element.addEventListener("focus", () => setTooltip(element, tooltip)) }`
	for _, sample := range []struct {
		name, source, helper string
		shown                bool
	}{
		{"a helper hands the label to the host", effect, helper, false},
		{"a ref callback sets the tooltip", callback, helper, false},
		{"a helper that only draws an icon", effect, iconHelper, true},
		{"only an icon", iconOnly, helper, true},
		{"a setTooltip of the project", ownTooltip, helper, true},
		{"a callback that may leave first", conditional, helper, true},
		{"a callback that leaves without an element", guarded, helper, false},
		{"an empty tooltip", blank, helper, true},
		{"a helper that waits for an event", effect, hoverHelper, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			files := map[string]string{"/app/Button.tsx": sample.source, "/app/helpers.ts": sample.helper}
			file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app/Button.tsx"}, sample.source, core.ScriptKindTSX)
			document := a11ycore.JSXDocument(file, "/app/Button.tsx")
			shown, all := 0, 0
			for _, finding := range corerules.CheckMarkupInFileSystem(vfstest.FromMap(files, true), document) {
				if finding.RuleID() == "a11y-button-missing-name" {
					all++
					if finding.String("contextualReason") == "" {
						shown++
					}
				}
			}
			if all != 1 || (shown == 1) != sample.shown {
				t.Errorf("%d findings, %d shown", all, shown)
			}
		})
	}
}
