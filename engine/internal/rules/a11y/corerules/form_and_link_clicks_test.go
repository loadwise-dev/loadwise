package corerules_test

import "testing"

func TestClickThatRunsTheFormsSubmit(t *testing.T) {
	const rule = "a11y-clickable-non-interactive"
	const page = "/p/src/Search.tsx"
	example := func(name, form string, contextual bool) projectExample {
		source := "export function Search() {\n  const find = (event) => { event.preventDefault(); go(text); };\n  return " + form + ";\n}"
		return projectExample{name, page, rule, map[string]string{page: source, "/p/package.json": "{}"}, contextual}
	}
	const icon = `<div onClick={find}><Icon /></div>`
	checkProjects(t, []projectExample{
		example("one field", `<Form onSubmit={find}>`+icon+`<FormControl type="search" /></Form>`, true),
		example("submit button", `<form onSubmit={find}>`+icon+`<input /><input /><button>Find</button></form>`, true),
		example("two fields without a button", `<form onSubmit={find}>`+icon+`<input /><input /></form>`, false),
		example("only a text area", `<form onSubmit={find}>`+icon+`<textarea /></form>`, false),
		example("another function", `<form onSubmit={save}>`+icon+`<input /></form>`, false),
		example("another argument", `<form onSubmit={() => find(true)}>`+icon+`<input /></form>`, false),
		example("form that submits sometimes", `<form onSubmit={ready ? find : undefined}>`+icon+`<input /></form>`, false),
		example("submit button with a click of its own", `<form onSubmit={find}>`+icon+`<input /><input /><Button type="submit" onClick={track}>Find</Button></form>`, false),
		example("button that cancels its click", `<form onSubmit={find}>`+icon+`<input /><input /><button onClick={(event) => { event.preventDefault(); add(); }}>Add</button></form>`, false),
		example("submit button that cancels its click", `<form onSubmit={find}>`+icon+`<input /><button type="submit" onClick={(event) => { event.preventDefault(); add(); }}>Add</button></form>`, false),
		example("button of another form", `<form onSubmit={find}>`+icon+`<input /><input /><button type="submit" form="other">Go</button></form>`, false),
		example("disabled button stops Enter", `<form onSubmit={find}>`+icon+`<input /><button type="submit" disabled={busy}>Find</button></form>`, false),
		example("hidden button", `<form onSubmit={find}>`+icon+`<input /><button className="hidden">Find</button></form>`, false),
		example("field that handles Enter", `<form onSubmit={find}>`+icon+`<input onKeyDown={keep} /></form>`, false),
		example("field that only cancels Enter", `<form onSubmit={find}>`+icon+`<input onKeyDown={(event) => { if (event.key === 'Enter') event.preventDefault(); }} /></form>`, false),
		example("disabled field", `<form onSubmit={find}>`+icon+`<input disabled={busy} /></form>`, false),
		example("second field in a component", `<form onSubmit={find}>`+icon+`<input /><Select name="kind" /></form>`, false),
		example("component for several lines", `<form onSubmit={find}>`+icon+`<TextArea type="text" /></form>`, false),
	})
}

func TestClickOnInjectedLinks(t *testing.T) {
	const rule = "a11y-clickable-non-interactive"
	const page = "/p/src/Notice.tsx"
	example := func(name, handler string, contextual bool) projectExample {
		source := "export function Notice({ message }) {\n  const openLink = (event) => {\n    " + handler + "\n  };\n  return <p dangerouslySetInnerHTML={{ __html: message }} onClick={openLink} />;\n}"
		return projectExample{name, page, rule, map[string]string{page: source, "/p/package.json": "{}"}, contextual}
	}
	checkProjects(t, []projectExample{
		example("anchor by tag", `if (event.target.tagName.toLowerCase() === 'a') { visit(event.target.href); }`, true),
		example("anchor by selector", `const found = event.target.closest('a[href]'); if (found) { visit(found.href); }`, true),
		example("class of any element", `if (event.target.classList.contains('text-link')) { visit(id); }`, false),
		{"class test written in the attribute", page, rule, map[string]string{page: "export const Notice = ({ message }) => <p dangerouslySetInnerHTML={{ __html: message }} onClick={(e) => { if (e.target.classList.contains('text-link')) { visit(id); } }} />;", "/p/package.json": "{}"}, false},
		example("nothing without an anchor", `const found = event.target.closest('a'); if (!found) return; visit(found.href);`, true),
		example("every click but one on a link", `if (event.target.closest('a')) return; startEditing();`, false),
		example("every click but one on a link, by tag", `if (event.target.tagName === 'A') { return; } startEditing();`, false),
		example("every click but one on a link, by variable", `const found = event.target.closest('a'); if (found) return; startEditing();`, false),
		{"imported function that copies", page, rule, map[string]string{page: "import { copyLink } from './share';\nexport const Notice = ({ message }) => <p dangerouslySetInnerHTML={{ __html: message }} onClick={copyLink} />;", "/p/package.json": "{}"}, false},
		{"imported function that opens the link", page, rule, map[string]string{page: "import { handleLinkClick } from './links';\nexport const Notice = ({ message }) => <p dangerouslySetInnerHTML={{ __html: message }} onClick={handleLinkClick} />;", "/p/package.json": "{}"}, true},
		example("selector of a class", `if (event.target.closest('.link')) { visit(id); }`, false),
	})
}

func TestBackdropBesideAComponentThatReportsDismissal(t *testing.T) {
	const rule = "a11y-clickable-non-interactive"
	const page = "/p/src/Sheet.vue"
	example := func(name, event string, contextual bool) projectExample {
		source := `<template><x-sheet ` + event + `><slot /></x-sheet><div v-if="shown" class="fixed inset-0" @click="() => controller.dismiss()"></div></template>`
		return projectExample{name, page, rule, map[string]string{page: source, "/p/package.json": "{}"}, contextual}
	}
	checkProjects(t, []projectExample{
		example("only reports it", `@gone="() => emit('did-dismiss')"`, false),
		example("runs it", `@cancel="() => controller.dismiss()"`, true),
	})
}
