package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// verdictCounts counts the findings of one rule that carry no reason to leave them out.
func verdictCounts(fileSystem vfs.FS, document *template.MarkupDocument, ruleID string) (shown, hidden int) {
	for _, finding := range corerules.CheckMarkupInFileSystem(fileSystem, document) {
		switch {
		case finding.RuleID() != ruleID:
		case finding.String("contextualReason") == "":
			shown++
		default:
			hidden++
		}
	}
	return shown, hidden
}

type pathSample struct {
	file, source, companion string
	reachable               bool
}

func checkPaths(t *testing.T, ruleID string, samples map[string]pathSample) {
	t.Helper()
	for name, sample := range samples {
		files := map[string]string{"/app/view.ts": sample.companion}
		fileSystem := vfstest.FromMap(files, true)
		path := "/app/" + sample.file
		var document *template.MarkupDocument
		switch {
		case strings.HasSuffix(sample.file, ".tsx"):
			source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: "/app/view.tsx"}, sample.source, core.ScriptKindTSX)
			document = a11ycore.JSXDocument(source, sample.file)
		case strings.HasSuffix(sample.file, ".vue"):
			document = template.TemplateDocument(path, sample.source, template.DialectVue, nil)
		case strings.HasSuffix(sample.file, ".htm"):
			document = template.TemplateDocument(path, sample.source, template.DialectHTML, nil)
		default:
			document = template.TemplateDocument(path, sample.source, template.DialectAngular, nil)
		}
		shown, hidden := verdictCounts(fileSystem, document, ruleID)
		if shown+hidden == 0 || (shown == 0) != sample.reachable {
			t.Errorf("%s: %d shown, %d hidden, want reachable=%v", name, shown, hidden, sample.reachable)
		}
	}
}

func TestClickReachableByAnotherPath(t *testing.T) {
	const delegating = `export class View {
    onNotice(event: Event): void {
        event.preventDefault();
        if (!(event.target instanceof HTMLAnchorElement)) {
            return;
        }
        this.recover();
    }
}`
	const notice = `<div [innerHTML]="notice" (click)="onNotice($event)"></div>`
	const tile = `<template><div tabindex="0" @keyup.self="onKey"><ul @click.stop="expand"><li>a</li></ul></div></template>
<script>export default { methods: {
	onKey(key) {
		switch (key.code) {
		case 'Enter':
			this.expand()
			break
		}
	},
} }</script>`
	const rows = `@for (entry of entries; track entry.id) {
  <table><tr (click)="pick(entry)"><td><input type="checkbox" aria-label="Pick" (click)="$event.stopPropagation()" (change)="pick(entry)" /></td></tr></table>
}`
	const list = `export const Choices = ({ choices, highlightedIndex, choose }) => <ul>{choices.map((choice, position) =>
	<li key={choice} className={position === highlightedIndex ? 'on' : ''} onClick={() => choose(choice)}>{choice}</li>)}</ul>;`
	const section = `export const Section = ({ foldable, flip }) => {
	const onFlip = foldable ? () => flip() : undefined;
	return <div onClick={onFlip}>Title {foldable && <Button type="button" />}</div>;
};`
	const card = `export const Card = ({ open }) => <div className="card">
	<img src="a.png" alt="" onClick={() => open(7)} />
	<Button tabIndex={rovingIndex} onClick={() => open(7)}>Start</Button></div>;`
	const field = `export const Search = () => <div onClick={focusInput}><Icon /><Field /></div>;`
	change := strings.Replace
	checkPaths(t, "a11y-clickable-non-interactive", map[string]pathSample{
		"delegates links":      {"view.html", notice, delegating, true},
		"delegates any target": {"view.html", notice, change(delegating, "HTMLAnchorElement", "HTMLImageElement", 1), false},
		"acts before guard":    {"view.html", notice, change(delegating, "event.preventDefault();", "this.track();", 1), false},
		"ancestor key":         {"view.vue", tile, "", true},
		"other key":            {"view.vue", change(tile, "'Enter'", "'KeyE'", 1), "", false},
		"other action":         {"view.vue", change(tile, "this.expand()", "this.remove()", 1), "", false},
		"ancestor not a stop":  {"view.vue", change(tile, `tabindex="0"`, "", 1), "", false},
		"row checkbox":         {"view.html", rows, "", true},
		"checkbox other call":  {"view.html", change(rows, `(change)="pick(entry)"`, `(change)="mark(entry)"`, 1), "", false},
		"conditional box":      {"view.html", change(rows, "<td>", "<td>@if (editable) {", 1), "", false},
		"owner's cursor":       {"view.tsx", list, "", true},
		"chosen row":           {"view.tsx", change(list, "highlightedIndex", "highlighted", 2), "", false},
		"own cursor":           {"view.tsx", change(list, "({ choices, highlightedIndex, choose })", "({ choices, choose })", 1), "", false},
		"shared condition":     {"view.tsx", section, "", true},
		"other condition":      {"view.tsx", change(section, "{foldable && <", "{other && <", 1), "", false},
		"roving button":        {"view.tsx", card, "", true},
		"removed from tabbing": {"view.tsx", change(card, "tabIndex={rovingIndex}", "tabIndex={-1}", 1), "", false},
		"focuses field":        {"view.tsx", field, "", true},
		"opens something":      {"view.tsx", change(field, "focusInput", "openPanel", 1), "", false},
	})
}

func TestEmptyButtonNamedElsewhere(t *testing.T) {
	const outlet = `<button type="button"><ng-container *ngTemplateOutlet="caption" /></button>
<ng-template #caption><span>{{ title }}</span></ng-template>`
	const byReference = `<button #fold type="button"></button>`
	const component = `export class View {
  @ViewChild('fold') private foldRef: ElementRef;
  update() {
    const fold = this.foldRef.nativeElement;
    fold.title = this.label;
  }
}`
	const byId = `<template><button id="more" type="button"></button></template>
<script>const nodes = { more: document.getElementById("more") }; nodes.more.textContent = label;</script>`
	const submitter = `<form><button type="submit" class="hidden" tabindex="-1"></button></form>`
	change := strings.Replace
	checkPaths(t, "a11y-button-missing-name", map[string]pathSample{
		"template text":      {"view.html", outlet, "", true},
		"icon template":      {"view.html", change(outlet, "<span>{{ title }}</span>", `<i class="x"></i>`, 1), "", false},
		"written title":      {"view.html", byReference, component, true},
		"only a class":       {"view.html", byReference, change(component, "fold.title", "fold.className", 1), false},
		"written by id":      {"view.vue", byId, "", true},
		"other element":      {"view.vue", change(byId, `getElementById("more")`, `getElementById("less")`, 1), "", false},
		"implicit submitter": {"view.htm", submitter, "", true},
		"visible submitter":  {"view.htm", change(submitter, ` class="hidden"`, "", 1), "", false},
		"plain button":       {"view.vue", `<template><button type="button"></button></template>`, "", false},
	})
}

func TestVideoSilencedByItsComponent(t *testing.T) {
	const view = `<video autoplay #feed></video>`
	const camera = `navigator.mediaDevices.getUserMedia({ video: true })`
	checkPaths(t, "a11y-media-autoplay", map[string]pathSample{
		"camera in script": {"view.html", view, camera, true},
		"with microphone":  {"view.html", view, strings.Replace(camera, "video: true", "video: true, audio: true", 1), false},
		"muted in script":  {"view.html", view, `this.videoElement.muted = true`, true},
		"unmuted":          {"view.html", view, `this.videoElement.muted = false`, false},
		"no script":        {"view.html", view, "", false},
	})
}

func TestUnnamedClickHandlerBorrowsNoOtherFunction(t *testing.T) {
	checkPaths(t, "a11y-clickable-non-interactive", map[string]pathSample{
		"inline statement beside an unrelated guarded callback": {file: "view.html",
			source: `<div (click)="open(item, true)">Open</div>`,
			companion: `links.forEach(
  (event) => {
    if (!(event.target instanceof HTMLAnchorElement)) { return; }
    follow(event);
  }
);`},
	})
}
