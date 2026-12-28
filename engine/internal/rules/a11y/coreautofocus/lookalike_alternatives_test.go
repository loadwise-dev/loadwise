package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Each hidden case stands next to realistic code that looks alike but leaves the keyboard without the action.
func TestAlternativesThatOnlyLookEqual(t *testing.T) {
	focus := func(field string) string {
		return `function S({ activate, ready }) { return <div onClick={activate}>` + field + `<b>x</b></div> }`
	}
	link := func(handler, link string) string {
		return `function C({ url, draft, item, remember }) { return <div onClick={() => { ` + handler + ` }}>` + link + `</div> }`
	}
	const plain = `<a href={url}>open</a>`
	button := func(handler string) string {
		return `function R({ open }) { return <div onClick={(e) => { ` + handler + ` }}><button>More</button><b>x</b></div> }`
	}
	choice := func(field string) string {
		return `function R({ item, bulkMode, toggleSelect }) { return <div onClick={() => toggleSelect(item.id)}>` + field + `<b>x</b></div> }`
	}
	const box = `<input type="checkbox" checked={item.on} onChange={() => toggleSelect(item.id)} />`
	row := func(attrs, body string) string {
		return `function Row({ name, isActive, onSelect, onRemove }) { const ref = useRef(null); useEffect(() => { if (isActive) ref.current?.scrollIntoView(); }, [isActive]); return <div ` + attrs + `>` + body + `</div> }`
	}
	for name, example := range map[string]struct {
		source string
		hidden bool
		file   string
	}{
		"focus base":                {focus(`<input onFocus={activate} />`), true, ""},
		"focus conditional":         {focus(`{ready && <input onFocus={activate} />}`), false, ""},
		"focus conditional parent":  {focus(`{ready && <p><input onFocus={activate} /></p>}`), false, ""},
		"focus both branches":       {focus(`{ready ? <><i>a</i><Button onFocus={(...a) => { activate?.(...a) }}>D</Button></> : <Field onFocus={activate} />}`), true, ""},
		"focus on plain div":        {focus(`<p onFocus={activate}>text</p>`), false, ""},
		"focus guarded":             {focus(`<input onFocus={() => ready && activate()} />`), false, ""},
		"focus other argument":      {focus(`<input onFocus={() => activate(false)} />`), false, ""},
		"focus hidden parent":       {focus(`<p hidden><input onFocus={activate} /></p>`), false, ""},
		"focus hidden type":         {focus(`<input type="hidden" onFocus={activate} />`), false, ""},
		"link base":                 {link(`navigate(url)`, plain), true, ""},
		"link location branch":      {link(`if (draft) { window.location.href = "/edit"; return; } navigate(url);`, plain), false, ""},
		"link assign branch":        {link(`if (draft) { item.expanded = true; return; } navigate(url);`, plain), false, ""},
		"link if url":               {link(`if (url) { navigate(url); }`, plain), true, ""},
		"link destructured shadow":  {link(`const { id, url } = item; navigate(url);`, plain), false, ""},
		"link stop+prevent":         {link(`navigate(url);`, `<a href={url} onClick={(e) => { e.preventDefault(); e.stopPropagation(); preview(); }}>open</a>`), false, ""},
		"link stop+assign":          {link(`item.seen = true; navigate(url);`, `<a href={url} onClick={(e) => e.stopPropagation()}>open</a>`), false, ""},
		"button base":               {button(`open();`), true, ""},
		"button in variable":        {button(`const hit = e.target.closest("button"); if (hit) return; open();`), false, ""},
		"button cast negated":       {button(`if (!(e.target as HTMLElement).closest("button")) open();`), false, ""},
		"button cast return":        {button(`if ((e.target as HTMLElement).closest("button")) return; open();`), false, ""},
		"button instanceof negated": {button(`if (!(e.target instanceof HTMLButtonElement)) open();`), false, ""},
		"button instanceof return":  {button(`if (e.target instanceof HTMLButtonElement) return; open();`), false, ""},
		"button matches":            {button(`if (e.target.matches("button, button *")) return; open();`), false, ""},
		"button list":               {button(`if (["BUTTON", "A"].includes(e.target.tagName)) return; open();`), false, ""},
		"button only":               {button(`if (!e.target.closest("button")) return; open();`), true, ""},
		"choice item mode":          {choice(`{item.deletable && ` + box + `}`), false, ""},
		"link destructured rename":  {link(`const { url: address } = item; navigate(url);`, plain), true, ""},
		"link query":                {`function C({ id, on }) { return <div onClick={() => { if (on) navigate("/x?id=1"); }}><a href={"/x?id=1"}>open</a></div> }`, true, ""},
		"button double not":         {button(`const hit = !!e.target.closest("button"); if (hit) return; open();`), false, ""},
		"button variable positive":  {button(`const hit = e.target.closest("button"); if (!hit) return; open();`), true, ""},
		"choice base":               {choice(box), true, ""},
		"choice jsx mode":           {choice(`{bulkMode && ` + box + `}`), false, ""},
		"choice same condition":     {`function R({ item, bulkMode, toggleSelect }) { return <div onClick={() => { if (bulkMode) toggleSelect(item.id) }}>{bulkMode && ` + box + `}<b>x</b></div> }`, true, ""},
		"disclosure argument":       {`function R({ item, toggle }) { return <div onClick={() => toggle("details")}>` + `<input type="checkbox" checked={item.on} onChange={() => toggleSelect(item.id)} />` + `<b>x</b></div> }`, false, ""},
		"row autocomplete":          {row(`ref={ref} className={isActive ? "on" : ""} onClick={onSelect}`, `<b>x</b>`), true, "TagAutocomplete.tsx"},
		"row suggestions sidebar":   {row(`ref={ref} className={isActive ? "on" : ""} onClick={onSelect}`, `<b>x</b>`), false, "SuggestionCard.tsx"},
		"row mentions inbox":        {row(`ref={ref} className={isActive ? "on" : ""} onClick={onSelect}`, `<b>x</b>`), false, "MentionsFeed.tsx"},
		"row mention popover":       {row(`ref={ref} className={isActive ? "on" : ""} onClick={onSelect}`, `<b>x</b>`), true, "MentionPopover.tsx"},
		"row remove icon":           {row(`ref={ref}`, `<span className={isActive ? "on" : ""} onClick={onRemove}>Remove</span>`), false, "TagAutocomplete.tsx"},
	} {
		t.Run(name, func(t *testing.T) {
			if example.file == "" {
				example.file = "row.tsx"
			}
			assertClickContext(t, namedPage(example.file, example.source), example.hidden)
		})
	}
}

func TestVueAlternativesThatOnlyLookEqual(t *testing.T) {
	variants(t, `<template><div @click="router.push(item.url)"><a :href="item.url" @click.stop="">open</a><b>x</b></div></template>`, map[string]string{
		`@click.stop=""`: `@click.stop.prevent="preview(item)"`,
	}, vuePage)
	variants(t, `<template><div @click="item.locked || toggleSelect(item)"><input v-if="!item.locked" type="checkbox" :checked="item.picked" @change="toggleSelect(item)"><b>x</b></div></template>`, map[string]string{
		`"item.locked || `: `"`,
	}, vuePage)
}

func namedPage(name, source string) *template.MarkupDocument {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/" + name, Path: tspath.Path("/r/" + name)}, source, core.ScriptKindTSX)
	return a11ycore.JSXDocument(file, name)
}
