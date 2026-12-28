package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

// refComponent is a component with one empty button; code runs in it before the button is returned.
func refComponent(code, button string) string {
	return `import { MarkdownRenderer } from "obsidian"; import katex from "katex";
export function Quiz({ app, text, open }) { const answer = useRef(null); const title = useRef(null); const rows = useRef([]); ` + code + ` return <div>` + button + `</div> }`
}

func TestButtonFilledThroughItsRef(t *testing.T) {
	const button, kept = `<button ref={answer} />`, `<button ref={(el) => (rows.current[i] = el)} />`
	const block = `<button ref={(el) => { rows.current[i] = el }} />`
	const render = `MarkdownRenderer.render(app, text, answer.current, "")`
	effect := func(body, inputs string) string { return `useEffect(() => { ` + body + ` }` + inputs + `);` }
	for _, sample := range []struct {
		name, source string
		contextual   bool
	}{
		{"rendered into the ref", refComponent(effect(render, ", [text]"), button), true},
		{"formula rendered into the ref", refComponent(effect(`katex.render(text, answer.current)`, ", [text]"), button), true},
		{"text assigned", refComponent(effect(`answer.current!.textContent = text`, ""), button), true},
		{"label set", refComponent(effect(`answer.current?.setAttribute("aria-label", text)`, ""), button), true},
		{"only when the node is there", refComponent(effect(`if (answer.current) `+render, ", [text]"), button), true},
		{"returns when the node is missing", refComponent(effect(`if (!answer.current) return; `+render, ", [text]"), button), true},
		{"each kept node is filled", refComponent(effect(`rows.current.forEach((row, i) => { if (row) MarkdownRenderer.render(app, text[i], row, "") })`, ", [text]"), kept), true},
		{"kept by a callback with a body", refComponent(effect(`rows.current.forEach((row) => { row.title = text })`, ""), block), true},
		{"filled under the condition that shows it", refComponent(effect(`if (answer.current && open === 1) `+render, ", [open]"), `{open === 1 && `+button+`}`), true},

		{"filled through a constant", refComponent(effect(`const node = answer.current; if (!node) return; node.textContent = text`, ", [text]"), button), true},
		{"shown for each item of an input", refComponent(effect(`rows.current.forEach((row, i) => { if (row) row.title = text[i] })`, ", [text]"), `{text.map((_, i) => `+kept+`)}`), true},

		{"a constant of the same name elsewhere", refComponent(`const show = () => { const node = answer.current; node.focus() };`+effect(`const node = title.current; node.textContent = text`, ""), button), false},
		{"shown for each item of a list that loads later", refComponent(effect(`rows.current.forEach((row) => { if (row) row.title = text })`, ", []"), `{text.map((_, i) => `+kept+`)}`), false},
		{"shown when the condition does not hold", refComponent(effect(`if (open) `+render, ", [open]"), `{open ? null : `+button+`}`), false},
		{"filled under another condition", refComponent(effect(`if (answer.current && app.failed) `+render, ", [text]"), button), false},
		{"another early return", refComponent(effect(`if (app.failed) return; `+render, ", [text]"), button), false},
		{"shown after the only run of the effect", refComponent(effect(`if (answer.current) `+render, ", []"), `{open && `+button+`}`), false},
		{"loading screen before the only run", refComponent(effect(`if (answer.current) `+render, ", []")+` if (!text) return null;`, button), false},
		{"filled on hover", refComponent(`const hover = () => { answer.current.title = text };`, `<button ref={answer} onMouseEnter={hover} />`), false},
		{"filled in a listener", refComponent(effect(`addEventListener("copy", () => { answer.current.title = "Copied" })`, ", []"), button), false},
		{"emptied", refComponent(effect(`answer.current.textContent = ""`, ""), button), false},
		{"filled and emptied later", refComponent(effect(render, ", [text]")+` const reset = () => { answer.current.textContent = "" };`, button), false},
		{"rendered from nothing", refComponent(effect(`MarkdownRenderer.render(app, "", answer.current, "")`, ""), button), false},
		{"commented out", refComponent(`// `+render+"\n", button), false},
		{"the ref of another component", refComponent(effect(render, ""), `<p ref={answer} />`) + ` function Bar() { const answer = useRef(null); return <button ref={answer} /> }`, false},
		{"a renderer of the project", `import { MarkdownRenderer } from "./icons"; export function Quiz({ app, text }) { const answer = useRef(null); useEffect(() => { ` + render + ` }); return <button ref={answer} /> }`, false},
		{"only focused", refComponent(effect(`answer.current.focus()`, ""), button), false},
		{"a component is mounted in it", refComponent(effect(`ReactDOM.render(menu, answer.current)`, ""), button), false},
		{"an icon only", refComponent(effect(`setIcon(answer.current, "x")`, ""), button), false},
		{"another node is filled", refComponent(effect(`title.current.textContent = text`, ""), button), false},
		{"kept nodes only measured", refComponent(effect(`rows.current.forEach((row) => { measure(row) })`, ""), kept), false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/quiz.tsx"}, sample.source, core.ScriptKindTSX)
			findings := 0
			for _, finding := range corerules.CheckMarkupInFileSystem(nil, a11ycore.JSXDocument(file, "quiz.tsx")) {
				if finding.RuleID() == "a11y-button-missing-name" {
					findings++
					if (finding.String("contextualReason") != "") != sample.contextual {
						t.Errorf("unexpected context %q", finding.String("contextualReason"))
					}
				}
			}
			if findings != 1 {
				t.Errorf("%d findings", findings)
			}
		})
	}
}
