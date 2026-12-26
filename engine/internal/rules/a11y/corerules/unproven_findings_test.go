package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

type evidenceExample struct {
	name, page, source string
	contextual         bool
}

func checkEvidence(t *testing.T, ruleID string, examples []evidenceExample) {
	t.Helper()
	for _, example := range examples {
		t.Run(example.name, func(t *testing.T) {
			expectContext(t, map[string]string{example.page: example.source}, example.page, ruleID, example.contextual)
		})
	}
}

func component(markup string) string {
	return "export function View(props) { return (" + markup + "); }"
}

// The missing type matters only when submitting the form does something the click does not.
func TestTypelessButtonNeedsASubmitEffect(t *testing.T) {
	const angular, react = "/app/src/edit.component.html", "/app/src/edit.tsx"
	checkEvidence(t, "a11y-button-missing-type", []evidenceExample{
		{"angular main action", angular, `<form [formGroup]="form"><button (click)="saveDetails()">Done</button></form>`, true},
		{"angular main label", angular, `<form><button (click)="proceed()"><i class="icon"></i> {{ 'ACCOUNT.SAVE' | translate }}</button></form>`, true},
		{"angular handler named after its event", angular, `<form><button (click)="onRename()">Go</button></form>`, true},
		{"angular cancel", angular, `<form [formGroup]="form"><button (click)="cancel()">Cancel</button></form>`, false},
		{"angular dialog behind a main label", angular, `<form><button (click)="openImport()">Import</button></form>`, false},
		{"angular assignment", angular, `<form><button (click)="editing = true">Update</button></form>`, false},
		{"angular word that only starts like a verb", angular, `<form><button (click)="searchable()">Applied filters</button></form>`, false},
		{"angular with submit", angular, `<form [formGroup]="form" (ngSubmit)="save()"><button (click)="close()">Close</button></form>`, false},
		{"dialog directive", angular, `<form (ngSubmit)="save()"><button mat-dialog-close (click)="close()">Close</button></form>`, true},
		{"same action", react, `function View() { const handleSave = () => { store(); }; return <form onSubmit={handleSave}><button onClick={handleSave}>Save</button></form>; }`, false},
		{"same action without the event", react, component(`<form onSubmit={() => props.save()}><button onClick={() => props.save()}>Save</button></form>`), false},
		{"same action after the form cancels", react, component(`<form onSubmit={(event) => { event.preventDefault(); save(); }}><button onClick={save}>Save</button></form>`), false},
		{"same handler from elsewhere", react, component(`<form onSubmit={props.handleSave}><button onClick={props.handleSave}>Save</button></form>`), true},
		{"same handler made by a form library", react, component(`<form onSubmit={handleSubmit(save)}><button onClick={handleSubmit(save)}>Save</button></form>`), true},
		{"same action, click cancelled", react, `function View() { const handleSave = (event) => { event.preventDefault(); store(); }; return <form onSubmit={handleSave}><button onClick={handleSave}>Save</button></form>; }`, true},
		{"same function, other step", react, component(`<form onSubmit={() => setStep(step + 1)}><button onClick={() => setStep(step - 1)}>Back</button></form>`), false},
		{"same function, other page", react, component(`<form onSubmit={() => goTo('next')}><button onClick={() => goTo('prev')}>Back</button></form>`), false},
		{"submit function only cancels", react, `function View() { const stay = (event) => { event.preventDefault(); }; return <form onSubmit={stay}><button onClick={next}>Next</button></form>; }`, true},
		{"submit function declared twice", react, `function Other() { const stay = (event) => { event.preventDefault(); }; return <p onCopy={stay}>Hi</p>; } function View() { const stay = () => { save(); }; return <form onSubmit={stay}><button onClick={next}>Next</button></form>; }`, false},
		{"submit function received as a prop", react, `function Other() { const stay = (event) => { event.preventDefault(); }; return <p onCopy={stay}>Hi</p>; } function View({ stay }) { return <form onSubmit={stay}><button onClick={next}>Next</button></form>; }`, false},
		{"angular main action after another submit button", angular, `<form><button>Cancel</button><button (click)="saveDetails()">Save</button></form>`, false},
		{"angular main action after a plain button", angular, `<form><button type="button">Cancel</button><button (click)="saveDetails()">Save</button></form>`, true},
		{"other action", react, component(`<form onSubmit={handleSave}><button onClick={handleClose}>Close</button></form>`), false},
		{"submit only cancels", react, component(`<form onSubmit={(event) => event.preventDefault()}><button onClick={handleClose}>Close</button></form>`), true},
	})
}

func TestAutocompleteNeedsTheVisitorsOwnField(t *testing.T) {
	const page = "/app/src/form.tsx"
	checkEvidence(t, "a11y-input-missing-autocomplete", []evidenceExample{
		{"unknown owner", page, component(`<form><h2>Recipient</h2><input type="email" name="email" /></form>`), true},
		{"label above its wrappers", page, component("<div><label>\n{t('profile.email')}\n</label>\n<div>\n<div>\n<div>\n<div>\n<input type=\"email\" name=\"email\" /></div></div></div></div></div>"), false},
		{"contact page", "/app/src/Contact.tsx", component(`<form><input type="email" name="email" /></form>`), false},
		{"contact heading", page, component(`<section><h1>Contact</h1><form><input type="email" name="email" /></form></section>`), false},
		{"address book", "/app/src/contacts/Contact.tsx", component(`<form><input type="email" name="email" /></form>`), true},
		{"contact of a customer list", page, component(`<section><h1>Contact</h1><form><input type="email" name="email" /><button type="submit">Save contact</button></form></section>`), true},
		{"send a message", page, component(`<form><h2>Send us a message</h2><input type="email" name="email" /></form>`), false},
		{"send message label", page, component(`<form><input type="email" name="email" /><button type="submit">Send message</button></form>`), false},
		{"message with a name and an address", page, component(`<form><input name="name" /><input type="email" name="email" /><textarea name="message" /></form>`), false},
		{"notes with a name and an address", page, component(`<form><input name="name" /><input type="email" name="email" /><textarea name="notes" /></form>`), true},
		{"appointment", "/app/src/visit.tsx", component(`<form><h2>Book an appointment</h2><input type="email" name="email" /></form>`), false},
		{"booking", "/app/src/BookingForm.tsx", component(`<form><input type="email" name="email" /></form>`), false},
		{"reservation", page, component(`<form><h2>Reservation</h2><input type="email" name="email" /></form>`), false},
		{"enrolment", page, component(`<form><button type="submit">Enrol</button><input type="email" name="email" /></form>`), false},
		{"sign in", page, component(`<form><h2>Sign in</h2><input type="email" name="email" /></form>`), false},
	})
}

func TestViewportOfAPageNobodyZooms(t *testing.T) {
	const viewport = `<meta name="viewport" content="width=device-width, user-scalable=no">`
	checkEvidence(t, "a11y-viewport-zoom-disabled", []evidenceExample{
		{"framed page", "/app/public/preview-iframe.html", `<html lang="en"><head>` + viewport + `</head><body><p>Preview of the page</p></body></html>`, true},
		{"webview page", "/app/src/webview/pre/start.html", `<html lang="en"><head>` + viewport + `</head><body><p>Loading</p></body></html>`, true},
		{"embedded widget", "/app/public/widget.html", `<html lang="en"><head>` + viewport + `</head><body><p>Chat with us</p></body></html>`, true},
		{"framework page", "/app/public/framework.html", `<html lang="en"><head>` + viewport + `</head><body><p>About this framework</p></body></html>`, false},
		{"scripts only", "/app/public/bridge.html", `<html lang="en"><head>` + viewport + `</head><body><script src="bridge.js"></script></body></html>`, true},
		{"titled app started by a script", "/app/public/start.html", `<html lang="en"><head><title>Chat</title>` + viewport + `</head><body><script src="app.js"></script></body></html>`, false},
	})
}

func TestLanguageOfAPageNobodyEdits(t *testing.T) {
	const plainPage = `<html><head><title>Shop</title></head><body><p>Welcome to the shop</p></body></html>`
	checkEvidence(t, "a11y-html-missing-lang", []evidenceExample{
		{"redirect", "/app/public/old.html", `<html><head><meta http-equiv="refresh" content="0; url=/new"></head><body><p>This page has moved to a new place.</p></body></html>`, true},
		{"hashed bundle", "/app/public/bundled.html", `<html><head><title>Shop</title><script src="/assets/index-4f3a9c21.js"></script></head><body><p>Welcome</p></body></html>`, true},
		{"id in another site's address", "/app/public/busy.html", `<html><head><title>Busy</title><script src="https://cdn.example/consent/46ec-b48f677302.js"></script></head><body><p>We are busy</p></body></html>`, false},
		{"slow refresh", "/app/public/wait.html", `<html><head><meta http-equiv="refresh" content="30"></head><body><p>Please wait while the service starts.</p></body></html>`, false},
		{"generated icons", "/app/public/index.html", `<!-- Favicons generated by https://realfavicongenerator.net --><html><head><title>Map</title></head><body><p>Map of the area</p></body></html>`, false},
		{"generated", "/app/public/map.html", `<!-- Generated by MapTool --><html><head><title>Map</title></head><body><p>Map of the area</p></body></html>`, true},
		{"signed by a person", "/app/public/signed.html", `<!-- Created by Jane Doe, 2024 --><html><head><title>Map</title></head><body><p>Map of the area</p></body></html>`, false},
		{"signed by a person with a full date", "/app/public/signed.html", `<!-- Created by Jane Doe, 12.05.2024 --><html><head><title>Map</title></head><body><p>Map of the area</p></body></html>`, false},
		{"created with love", "/app/public/signed.html", `<!-- Created with love in Berlin --><html><head><title>Map</title></head><body><p>Map of the area</p></body></html>`, false},
		{"created with a page tool", "/app/public/exported.html", `<!-- Created with Microsoft Word --><html><head><title>Map</title></head><body><p>Map of the area</p></body></html>`, true},
		{"created with a released tool", "/app/public/exported.html", `<!-- Created with MapTool 3.2 --><html><head><title>Map</title></head><body><p>Map of the area</p></body></html>`, true},
		{"dated style sheet", "/app/public/dated.html", `<html><head><title>Shop</title><link rel="stylesheet" href="css/site-20240115.css"></head><body><p>Welcome</p></body></html>`, false},
		{"released docs of the project", "/app/docs/v-2.0/index.html", plainPage, false},
		{"own jQuery shop", "/app/jquery-shop/index.html", plainPage, false},
		{"released library", "/app/public/chosen_v1.8.7/index.html", plainPage, true},
		{"downloaded jQuery widget", "/app/vendor/jquery-tabs/index.html", plainPage, true},
		{"jQuery plugin", "/app/js/jquery.tabs/index.html", plainPage, true},
		{"printed layout", "/app/public/receipt.html", `<html><head><style>@page { size: A4 }</style></head><body><p>Total amount</p></body></html>`, true},
		{"splash screen", "/app/public/splash.html", `<html><head><title>Shop</title></head><body><img src="logo.svg" alt="Loading"></body></html>`, true},
		{"welcome page named splash", "/app/public/splash.html", `<html><head><title>Shop</title></head><body><p>Read about our shop</p></body></html>`, false},
		{"copied license", "/app/public/terms.html", `<html><head><title>Example Public License</title></head><body><p>Each Contributor grants you a license.</p></body></html>`, true},
		{"page about licenses", "/app/public/plans.html", `<html><head><title>Buy a license</title></head><body><p>Pick a plan.</p></body></html>`, false},
		{"kept out of the release", "/app/public/mock.html", `<html><head><title>Mock</title></head><body><!-- This file is not part of the production build. --><p>Account page</p></body></html>`, true},
		{"written by hand", "/app/public/about.html", `<html><head><title>About</title></head><body><p>About our company</p></body></html>`, false},
	})
}

func TestFilePickerOpenedByAnotherControl(t *testing.T) {
	const page = "/app/src/upload.tsx"
	view := func(class string) string {
		return component(`<div><button type="button" onClick={() => fileInput.current.click()}>Upload</button><input ref={fileInput} type="file" className="` + class + `" /></div>`)
	}
	checkEvidence(t, "a11y-missing-form-label", []evidenceExample{
		{"class may hide it", page, view("picker"), true},
		{"hidden only from view", page, view("sr-only"), false},
	})
}

func TestSliderNamesItsArrows(t *testing.T) {
	view := func(id string) string {
		return component(`<div><swiper-container navigation-next-el="#next-slide" /><button type="button" id="` + id + `" /></div>`)
	}
	checkEvidence(t, "a11y-button-missing-name", []evidenceExample{
		{"slider arrow", "/app/src/slides.tsx", view("next-slide"), true},
		{"other button", "/app/src/slides.tsx", view("close-slides"), false},
	})
}

func TestScriptNamesAButtonById(t *testing.T) {
	const page = "/app/public/index.html"
	view := func(script string) string {
		return `<html lang="en"><body><button type="button" id="play"></button><script>` + script + `</script></body></html>`
	}
	checkEvidence(t, "a11y-button-missing-name", []evidenceExample{
		{"direct", page, view(`document.getElementById("play").textContent = "Play";`), true},
		{"through a variable", page, view(`const play = document.getElementById("play"); play.title = "Play";`), true},
		{"never named", page, view(`document.getElementById("play").onclick = start;`), false},
		{"another element named", page, view(`document.getElementById("play").onclick = start; heading.textContent = "Player";`), false},
	})
}

func TestClickThatContentMayAnswer(t *testing.T) {
	const page = "/app/src/view.tsx"
	checkEvidence(t, "a11y-clickable-non-interactive", []evidenceExample{
		{"bare wrapper", page, component(`<span onClick={() => start()}>{props.children}</span>`), true},
		{"styled wrapper", page, component(`<div className="tab active" onClick={() => start()}>{props.children}</div>`), false},
		{"row repeats its checkbox", page, component(`<li onClick={() => toggleItem(item)}><Checkbox checked={item.on} /> {item.name}</li>`), true},
		{"row draws its state", page, component(`<li onClick={() => toggleItem(item)}><Checkbox tabIndex={-1} checked={item.on} /> {item.name}</li>`), false},
		{"handler for clicks outside", page, component(`<div className="drawer" onClick={handleClickOutside}><Panel /></div>`), true},
		{"row expands", page, component(`<li onClick={() => toggleExpanded(item)}><Checkbox checked={item.on} /> {item.name}</li>`), false},
		{"item around a link", page, component(`<li onClick={() => refreshLayout()}><a href="#details">Details</a></li>`), true},
		{"item around a link without a target", page, component(`<li onClick={() => refreshLayout()}><a>Details</a></li>`), false},
		{"backdrop", page, component(`<div className="modal-backdrop" onClick={() => setOpen(false)} />`), true},
		{"menu closes after a choice", page, component(`<ul onClick={() => setOpen(false)}><li><button type="button" onClick={rename}>Rename</button></li><li><a href="/export">Export</a></li></ul>`), true},
		{"menu of disabled choices", page, component(`<ul onClick={() => setOpen(false)}><li><button type="button" disabled onClick={rename}>Rename</button></li></ul>`), false},
		{"menu of choices nobody sees", page, component(`<ul onClick={() => setOpen(false)}><li><button type="button" style={{ display: "none" }} onClick={rename}>Rename</button></li></ul>`), false},
		{"menu whose handler calls its parameter", page, component(`<ul onClick={(setOpen) => setOpen(false)}><li><button type="button" onClick={rename}>Rename</button></li></ul>`), false},
		{"menu whose handler ignores its parameter", page, component(`<ul onClick={(event) => setOpen(false)}><li><button type="button" onClick={rename}>Rename</button></li></ul>`), true},
		{"menu whose handler starts with a bracket", page, component(`<ul onClick={event => (setOpen)(false)}><li><button type="button" onClick={rename}>Rename</button></li></ul>`), false},
		{"menu of a disabled group", page, component(`<fieldset disabled><ul onClick={() => setOpen(false)}><li><button type="button" onClick={rename}>Rename</button></li></ul></fieldset>`), false},
		{"menu with a disabled group", page, component(`<ul onClick={() => setOpen(false)}><fieldset disabled><button type="button" onClick={rename}>Rename</button></fieldset></ul>`), false},
		{"menu with rendered content", page, component(`<ul onClick={() => setOpen(false)}>{renderOther()}<li><button type="button" onClick={rename}>Rename</button></li></ul>`), false},
		{"menu with a computed label", page, component(`<ul onClick={() => setOpen(false)}>{open && <li><button type="button" onClick={() => { rename(); }}>{label}</button></li>}</ul>`), true},
		{"card with a link that leads nowhere", page, component(`<div onClick={() => navigate(item.url)}><a>{item.name}</a></div>`), false},
		{"card with the same link", page, component(`<div onClick={() => navigate(item.url)}><a href={item.url}>{item.name}</a></div>`), true},
		{"card with the same template address", page, component("<div onClick={() => navigate(`/orders/${order.id}`)}><Link to={`/orders/${order?.id}/`}>{order.name}</Link></div>"), true},
		{"card with the same joined address", page, component("<div onClick={() => { window.location.href = '/orders/' + order.id; }}><a href={`/orders/${order.id}`}>{order.name}</a></div>"), true},
		{"row with an edit link", page, component("<div onClick={() => navigate(`/orders/${order.id}`)}><Link to={`/orders/${order.id}/edit`}>Edit</Link></div>"), false},
		{"row that edits, with a link to view", page, component("<div onClick={() => navigate(`/orders/${order.id}/edit`)}><Link to={`/orders/${order.id}`}>View</Link></div>"), false},
		{"row with a link to its owner's page", page, component("<div onClick={() => navigate(`/orders/${order.id}`)}><a href={order.url}>Shop</a></div>"), false},
		{"template row with an edit link", "/app/src/orders.html", `<li onclick="location.href='/orders/{{ order.id }}/edit'"><a href="/orders/{{ order.id }}">Order</a></li>`, false},
		{"template row with the same link", "/app/src/orders.html", `<li onclick="location.href='/orders/{{ order.id }}'"><a href="/orders/{{order.id}}">Order</a></li>`, true},
		{"row selects, checkbox archives", page, component(`<li onClick={() => selectConversation(chat)}><Checkbox checked={chat.archived} onChange={() => archive(chat)} /> {chat.name}</li>`), false},
		{"row and checkbox select", page, component(`<li onClick={() => selectConversation(chat)}><Checkbox checked={chat.on} onChange={() => setSelected(chat)} /> {chat.name}</li>`), true},
		{"plan checks out", page, component(`<li onClick={() => checkout(plan)}><Checkbox checked={plan.yearly} /> {plan.name}</li>`), false},
		{"guest checks in", page, component(`<li onClick={() => checkIn(guest)}><Checkbox checked={guest.vip} /> {guest.name}</li>`), false},
		{"row checks its box", page, component(`<li onClick={() => checkItem(item)}><Checkbox checked={item.on} /> {item.name}</li>`), true},
		{"card with a plain button", page, component(`<div onClick={openCard}><p>Orders</p><button>More</button></div>`), true},
		{"conditional card with a plain button", page, component(`<section>{open && <div onClick={openCard}><p>Orders</p><button>More</button></div>}</section>`), true},
		{"conditional card with a conditional button", page, component(`<section>{open && <div onClick={openCard}><p>Orders</p>{admin && <button>More</button>}</div>}</section>`), false},
		{"card with a button in a conditional part", page, component(`<div onClick={openCard}><p>Orders</p>{admin && <span><button>More</button></span>}</div>`), false},
		{"svelte row with a submitting form", "/app/src/List.svelte", `{#each rows as row}<li on:click={openCard}><form action="/save"><button>Save</button></form></li>{/each}`, false},
		{"svelte row with a plain button in a form", "/app/src/List.svelte", `{#each rows as row}<li on:click={openCard}><form action="/save"><button type="button">More</button></form></li>{/each}`, true},
		{"svelte row with a submit button of the form around it", "/app/src/List.svelte", `{#each rows as row}<li on:click={openCard}><button type="submit">Save</button></li>{/each}`, false},
		{"svelte row with a menu toggle", "/app/src/List.svelte", `{#each rows as row}<li on:click={openCard}><button type="button" data-bs-toggle="dropdown">More</button></li>{/each}`, false},
		{"svelte row with a popover button", "/app/src/List.svelte", `{#each rows as row}<li on:click={openCard}><button type="button" popovertarget="more">More</button></li>{/each}`, false},
		{"svelte row with a button in a hidden part", "/app/src/List.svelte", `{#each rows as row}<li on:click={openCard}><p hidden><button>More</button></p></li>{/each}`, false},
		{"svelte row with a button", "/app/src/List.svelte", `{#each rows as row}<li on:click={openCard}><p>Orders</p><button>More</button></li>{/each}`, true},
		{"svelte row with a long tag", "/app/src/List.svelte", `{#each rows as row}<li class="` + strings.Repeat("rounded ", 100) + `" on:click={openCard}><p>Orders</p><button>More</button></li>{/each}`, true},
		{"svelte row with a conditional button", "/app/src/List.svelte", `{#each rows as row}<li on:click={openCard}><p>Orders</p>{#if admin}<button>More</button>{/if}</li>{/each}`, false},
		{"angular row with a conditional button", "/app/src/list.component.html", `@for (row of rows; track row) {<li (click)="openCard()"><p>Orders</p>@if (admin) {<button>More</button>}</li>}`, false},
		{"vue card with a button in a conditional part", "/app/src/Card.vue", `<template><div @click="openCard"><p>Orders</p><span v-if="admin"><button>More</button></span></div></template>`, false},
		{"card with another link", page, component(`<div onClick={() => navigate(item.url)}><a href={author.homepage}>{author.name}</a></div>`), false},
	})
}

func TestMinifiedPageIsBuildOutput(t *testing.T) {
	line := `<html><head><title>Shop</title></head><body><p>` + strings.Repeat("Welcome to our shop. ", 250) + `</p><script src="app.js"></script></body></html>`
	checkEvidence(t, "a11y-html-missing-lang", []evidenceExample{
		{"one long line", "/app/public/shop.html", line, true},
		{"embedded image", "/app/public/shop.html", strings.Replace(line, "</p>", `</p><img alt="Shop" src="data:image/png;base64,AAAA">`, 1), false},
		{"wrapped", "/app/public/shop.html", strings.ReplaceAll(line, "shop. ", "shop.\n"), false},
	})
}

func TestLanguageOfAPageOpenedByAProgram(t *testing.T) {
	const source = `<html><head><title>Encode</title></head><body><script src="encode.js"></script></body></html>`
	for page, contextual := range map[string]bool{"/app/bench/encode.html": true, "/app/src/offscreen/index.html": true, "/app/public/encode.html": false} {
		expectContext(t, map[string]string{"/app/package.json": `{"name":"app"}`, page: source}, page, "a11y-html-missing-lang", contextual)
	}
}

// Angular never posts such a form, so the finding says what the missing type does change.
func TestTypelessAngularButtonSaysWhatEnterDoes(t *testing.T) {
	for source, mentionsEnter := range map[string]bool{
		`<form><button (click)="cancel()">Cancel</button></form>`:                      true,
		`<form (ngSubmit)="save()"><button (click)="cancel()">Cancel</button></form>`:  false,
		`<form><button>Save</button><button (click)="cancel()">Cancel</button></form>`: false,
	} {
		document := template.TemplateDocument("/app/src/edit.component.html", source, template.DialectAngular, nil)
		findings := corerules.CheckMarkupInFileSystem(nil, document)
		if len(findings) != 1 || strings.Contains(findings[0].String("message"), "Enter") != mentionsEnter {
			t.Errorf("unexpected findings for %s: %v", source, findings)
		}
	}
}
