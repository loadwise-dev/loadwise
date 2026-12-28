package corerules_test

import "testing"

func TestImageInsideANamedButton(t *testing.T) {
	const page, svelte = "/app/src/Reaction.tsx", "/app/src/Preview.svelte"
	checkEvidence(t, "a11y-img-missing-alt", []evidenceExample{
		{"written label", page, component(`<button aria-label="Add a reaction"><span><img src={face} /></span></button>`), true},
		{"computed label", page, component(`<button aria-label={props.name}><img src={face} /></button>`), true},
		{"button by its role", page, component(`<div role="button" tabIndex={0} aria-label="Open" onClick={open} onKeyDown={open}><img src={face} /></div>`), true},
		{"element with a computed tag", svelte, `<svelte:element this={tag} role="button" aria-label={post.name}><img src={small} /></svelte:element>`, true},
		{"button without a label", page, component(`<button><img src={face} /> Add</button>`), false},
		{"empty label", page, component(`<button aria-label=""><img src={face} /> Add</button>`), false},
		{"label that may be missing", page, component(`<button aria-label={open ? "Close" : undefined}><img src={face} /></button>`), false},
		{"label from other props", page, component(`<button aria-label="Add" {...props}><img src={face} /></button>`), false},
		{"link with a label", page, component(`<a href="/start" aria-label="Start"><img src={face} /></a>`), false},
		{"other role", page, component(`<button role="menuitem" aria-label="Add"><img src={face} /></button>`), false},
		{"focusable image", page, component(`<button aria-label="Add"><img src={face} tabIndex={0} /></button>`), false},
		{"component named after a button", page, component(`<Button aria-label="Add"><img src={face} /></Button>`), false},
		{"link inside the button", page, component(`<div role="button" tabIndex={0} aria-label="Open" onClick={open} onKeyDown={open}><a href="/profile"><img src={face} /></a></div>`), false},
		{"computed tab stop inside the button", page, component(`<div role="button" tabIndex={0} aria-label="Open" onClick={open} onKeyDown={open}><span tabIndex={order}><img src={face} /></span></div>`), false},
		{"label of an object that may be missing", page, component(`<button aria-label={props.user?.name}><img src={face} /></button>`), false},
		{"label that is switched off", page, component(`<button aria-label={open ? "Close" : false}><img src={face} /></button>`), false},
	})
}
