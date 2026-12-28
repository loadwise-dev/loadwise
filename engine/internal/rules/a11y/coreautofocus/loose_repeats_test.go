package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestButtonInsideDoesNotHelpWhenTheWrapperSkipsButtons(t *testing.T) {
	const page = `function Row() {
  return <div onClick={(event) => { GUARD open(); }}><button>More</button><b>x</b></div>
}`
	assertClickContext(t, jsxPage(page), true)
	for name, guard := range map[string]string{
		"returns for a button tag":     `if (event.target.tagName === "BUTTON") return;`,
		"returns for a closest button": `if (event.target.closest("a, button")) { return; }`,
		"acts only on other elements":  `if (event.target.tagName !== "BUTTON")`,
	} {
		t.Run(name, func(t *testing.T) {
			assertClickContext(t, jsxPage(strings.Replace(page, "GUARD", guard, 1)), false)
		})
	}
}

func TestCheckboxForAnotherItemDoesNotRepeatTheSelection(t *testing.T) {
	variants(t, `function Row({ item }) {
  return <div onClick={() => toggleSelect(item.id)}><input type="checkbox" checked={picked[item.id]} onChange={() => toggleSelect(item.id)} /><b>x</b></div>
}`, map[string]string{
		"onChange={() => toggleSelect(item.id)}":                           "onChange={() => toggleSelect(header.id)}",
		"checked={picked[item.id]} onChange={() => toggleSelect(item.id)}": "checked={settings.enabled} onChange={toggleSetting}",
	}, jsxPage)
	assertClickContext(t, jsxPage(`function Form({ values }) {
  return <div onClick={() => toggleSelect('autoLogin', !values.autoLogin)}><Switch checked={values.autoLogin} /><b>x</b></div>
}`), true)
}

func TestCheckboxShownOnlyInSomeModeDoesNotRepeatTheSelection(t *testing.T) {
	variants(t, `<template><div @click="toggleSelect(item)"><input type="checkbox" :checked="item.picked" @change="toggleSelect(item)"><b>x</b></div></template>`, map[string]string{
		`<input type="checkbox"`: `<input v-if="bulkMode" type="checkbox"`,
	}, vuePage)
}

func TestSelectorInAGuardIsNotADisclosure(t *testing.T) {
	variants(t, `function Card({ item, disabled }) {
  return <div onClick={(e) => { if (e.target.closest("a,input,details")) return; if (!disabled) onToggle(item.id); }}><input type="checkbox" disabled={disabled} onChange={() => onToggle(item.id)} /><b>x</b></div>
}`, map[string]string{
		"onToggle(item.id); }}": "openMenu(item.id); }}",
	}, jsxPage)
}

func TestLinkDoesNotRepeatAnotherBranch(t *testing.T) {
	variants(t, `function Card({ url, draft }) {
  return <div onClick={() => { if (draft) { return; } navigate(url); }}><a href={url}>open</a></div>
}`, map[string]string{
		"return; }":         "edit(); return; }",
		"navigate(url); }}": "const url = pick(); navigate(url); }}",
	}, jsxPage)
}

func TestLinkThatKeepsItsClickDoesNotRepeatFurtherWork(t *testing.T) {
	const page = `function Card({ url }) {
  return <div onClick={() => { WORK navigate(url); }}><a href={url} onClick={(e) => e.stopPropagation()}>open</a></div>
}`
	assertClickContext(t, jsxPage(strings.Replace(page, "WORK", "", 1)), true)
	assertClickContext(t, jsxPage(strings.Replace(page, "WORK", "remember();", 1)), false)
	assertClickContext(t, jsxPage(strings.Replace(strings.Replace(page, "WORK", "remember();", 1), "e.stopPropagation()", "{ e.stopPropagation(); remember(); }", 1)), true)
}

func TestFocusRunsWhatTheWrapperClickRuns(t *testing.T) {
	variants(t, `function Sender() {
  return <div onClick={activate}><textarea onFocus={activate} disabled={locked} /><b>x</b></div>
}`, map[string]string{
		"onFocus={activate}": "onFocus={highlight}",
		"<textarea ":         "<textarea tabIndex={-1} ",
		"disabled={locked}":  "disabled",
		"onClick={activate}": "onClick={send}",
	}, jsxPage)
}

func TestSuggestionRowFollowsItsOwnersHighlight(t *testing.T) {
	const source = `function Option({ name, isSelected, onSelect }: { name: string; isSelected: boolean; onSelect: () => void }) {
  const ref = useScrollToSelected(isSelected);
  return <div ref={ref} className={isSelected ? "on" : ""} onClick={onSelect}><b>{name}</b></div>
}`
	assertClickContext(t, suggestionPage(source), true)
	assertClickContext(t, suggestionPage(strings.Replace(source, "({ name, isSelected, onSelect }: { name: string; isSelected: boolean; onSelect: () => void }) {", "(props) {\n  const { name, isSelected, onSelect } = props;", 1)), true)
	assertClickContext(t, jsxPage(source), false)
	assertClickContext(t, suggestionPage(strings.Replace(source, "useScrollToSelected(isSelected)", "useRef(null)", 1)), false)
}

func TestBackdropAroundAPanelInAContextProvider(t *testing.T) {
	variants(t, `function Popup({ onClose, children }) {
  useEffect(() => { window.addEventListener("keydown", (e) => { if (e.key === "Escape") onClose(); }) }, []);
  return <div style={{ position: "fixed", top: 0 }} onClick={onClose}><Size.Provider value={1}><div onClick={(e) => e.stopPropagation()}>{children}</div></Size.Provider></div>
}`, map[string]string{
		`"Escape"`: `"Enter"`,
	}, jsxPage)
}

func suggestionPage(source string) *template.MarkupDocument {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/TagAutocomplete.tsx", Path: "/r/TagAutocomplete.tsx"}, source, core.ScriptKindTSX)
	return a11ycore.JSXDocument(file, "TagAutocomplete.tsx")
}

func TestNamedLinkHandlerThatDoesTheSameWorkStillRepeats(t *testing.T) {
	variants(t, `function Row({ url, onOpen }) {
  const follow = useCallback(
    (event) => {
      event.stopPropagation();
      onOpen();
    },
    [onOpen],
  );
  return <div onClick={() => { onOpen(); navigate(url); }}><a href={url} onClick={follow}>open</a></div>
}`, map[string]string{
		"{ onOpen(); navigate": "{ onOpen(); remember(); navigate",
	}, jsxPage)
}
