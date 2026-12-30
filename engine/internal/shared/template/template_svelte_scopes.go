// The Svelte block scopes one template region opens: which names each `{#each}`, `{#await}`, `{#snippet}` or `{@const}`
// binds, when a block sits in content that may not render, and the scope snapshot the rules read for one element.
package template

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// svelteScope is a scope opened by a block tag: the names it binds and the element depth it was opened at.
type svelteScope struct {
	block        string
	names        *jskit.Set[string]
	elementDepth int
}

// svelteBraceContext is what one block marker needs from the parser: the open elements above it, the source
// positions, and the raw-HTML sink. The stack is read through a pointer because the parser pushes and pops it.
type svelteBraceContext struct {
	stack         *[]*openElement
	lineAndColumn PositionAt
	observers     *TemplateObservers
}

// blockMarker is `/^([#:/@])(\w+)/`: the prefix and the block word, or ok false.
func blockMarker(content string) (prefix byte, block string, markerLength int, ok bool) {
	if len(content) == 0 {
		return 0, "", 0, false
	}
	switch content[0] {
	case '#', ':', '/', '@':
	default:
		return 0, "", 0, false
	}
	wordEnd := 1
	for wordEnd < len(content) && isWordCharacter(content[wordEnd]) {
		wordEnd++
	}
	if wordEnd == 1 {
		return 0, "", 0, false
	}
	return content[0], content[1:wordEnd], wordEnd, true
}

// conditionalOpener is `/^([#/])(if|each|await|snippet)\b/`: the prefix and the block word, or ok false.
func conditionalOpener(content string) (prefix byte, block string, ok bool) {
	if len(content) == 0 || (content[0] != '#' && content[0] != '/') {
		return 0, "", false
	}
	wordEnd := 1
	for wordEnd < len(content) && isWordCharacter(content[wordEnd]) {
		wordEnd++
	}
	switch word := content[1:wordEnd]; word {
	case "if", "each", "await", "snippet":
		return content[0], word, true
	}
	return 0, "", false
}

// maxOverflowNames: names bound past the nesting limit are still tracked so a local helper that shadows an import
// hides no URL binding. Past this budget every name counts as unknown, so a pathological template cannot grow each
// scope snapshot.
const maxOverflowNames = 256

// svelteScopeTracker is SvelteScopeTracker.
type svelteScopeTracker struct {
	scopes    []*svelteScope
	rootNames *jskit.Set[string]
	// ambientSnapshot is nil for the TS `undefined`; ambientStale is the TS `null` ("recompute").
	ambientSnapshot  *jskit.Set[string]
	ambientStale     bool
	conditionalDepth int
	snippetDepth     int
	// overflowDepth counts the blocks opened past the nesting limit, which close in order without a tracked scope
	// frame. Their names still shadow, so they are collected until the outermost one closes. That over-approximates
	// names from nested blocks that closed earlier, which can only add contextual URL findings, never hide one.
	overflowDepth     int
	overflowNames     *jskit.Set[string]
	overflowNamesFull bool
}

func newSvelteScopeTracker() *svelteScopeTracker {
	return &svelteScopeTracker{rootNames: jskit.NewSet[string](), overflowNames: jskit.NewSet[string]()}
}

// conditionalBlockOpen is true while markup sits inside `{#if}`, `{#each}`, `{#await}` or a `{#snippet}` declaration.
func (t *svelteScopeTracker) conditionalBlockOpen() bool {
	return t.conditionalDepth > 0
}

// snippetBlockOpen is true while markup sits inside a `{#snippet}` declaration, which the component it is passed to
// renders.
func (t *svelteScopeTracker) snippetBlockOpen() bool {
	return t.snippetDepth > 0
}

// markScopeChanged marks the cached ambient scope stale after a frame that binds names opens or closes.
func (t *svelteScopeTracker) markScopeChanged() {
	t.ambientStale = true
}

// observeBrace reads the block marker of `content` and applies what it does to the current scope.
func (t *svelteScopeTracker) observeBrace(at int, content string, context *svelteBraceContext) {
	prefix, block, markerLength, ok := blockMarker(content)
	if !ok {
		return
	}
	expression := jskit.TrimStart(content[markerLength:])
	switch prefix {
	case '#':
		t.openBlock(block, expression, context)
	case '/':
		t.closeBlock(block)
	case ':':
		t.rebindBlock(block, expression)
	default:
		t.observeContentBlock(at, block, expression, context)
	}
}

// trackConditional: markup inside {#if}, {#each}, {#await} or a {#snippet} declaration may not render, so elements
// there count as conditional.
func (t *svelteScopeTracker) trackConditional(content string) {
	prefix, block, ok := conditionalOpener(content)
	if !ok {
		return
	}
	snippetChange := 0
	if block == "snippet" {
		snippetChange = 1
	}
	if prefix == '#' {
		t.conditionalDepth++
		t.snippetDepth += snippetChange
	} else if t.conditionalDepth > 0 {
		t.conditionalDepth--
		// Even a mismatched closer cannot leave more snippets than open blocks.
		t.snippetDepth = min(t.conditionalDepth, max(0, t.snippetDepth-snippetChange))
	}
}

// currentAmbientScope is the names every open scope contributes to an element at this point, cached until a scope
// changes. nil stands for the TS `undefined`.
func (t *svelteScopeTracker) currentAmbientScope(stack []*openElement) *jskit.Set[string] {
	if !t.ambientStale {
		return t.ambientSnapshot
	}
	scopes := jskit.NewSet(t.rootNames.Values()...)
	for _, ancestor := range stack {
		for _, name := range ancestor.scopedNames.Values() {
			scopes.Add(name)
		}
	}
	for _, scope := range t.scopes {
		for _, name := range scope.names.Values() {
			scopes.Add(name)
		}
	}
	for _, name := range t.overflowNames.Values() {
		scopes.Add(name)
	}
	t.ambientStale = false
	if scopes.Len() > 0 {
		t.ambientSnapshot = scopes
	} else {
		t.ambientSnapshot = nil
	}
	return t.ambientSnapshot
}

// elementScopes is the ambient names plus the ones this element binds itself.
func (t *svelteScopeTracker) elementScopes(frame *openElement, stack []*openElement) *jskit.Set[string] {
	ambient := t.currentAmbientScope(stack)
	if frame.scopedNames.Len() == 0 {
		return ambient
	}
	scopes := jskit.NewSet[string]()
	if ambient != nil {
		for _, name := range ambient.Values() {
			scopes.Add(name)
		}
	}
	for _, name := range frame.scopedNames.Values() {
		scopes.Add(name)
	}
	return scopes
}

func (t *svelteScopeTracker) openBlock(block string, expression string, context *svelteBraceContext) {
	if len(t.scopes) >= maxOpenElements {
		if context.observers != nil && context.observers.RawHtml != nil {
			panic(&TemplateBraceBudgetError{})
		}
		t.recordOverflowNames(svelteScopeNames(block, expression))
		t.overflowDepth++
		return
	}
	names := jskit.NewSet(svelteScopeNames(block, expression)...)
	t.scopes = append(t.scopes, &svelteScope{block: block, names: names, elementDepth: len(*context.stack)})
	if names.Len() > 0 {
		t.ambientStale = true
	}
}

func (t *svelteScopeTracker) closeBlock(block string) {
	if t.overflowDepth > 0 {
		t.overflowDepth--
		if t.overflowDepth == 0 && t.overflowNames.Len() > 0 {
			// Cleared in place: bindings reported earlier hold this set.
			for _, name := range t.overflowNames.Values() {
				t.overflowNames.Delete(name)
			}
			t.overflowNamesFull = false
			t.ambientStale = true
		}
		return
	}
	if len(t.scopes) == 0 || t.scopes[len(t.scopes)-1].block != block {
		return
	}
	popped := t.scopes[len(t.scopes)-1]
	t.scopes = t.scopes[:len(t.scopes)-1]
	if popped.names.Len() > 0 {
		t.ambientStale = true
	}
}

// rebindBlock: `{:else}`, `{:then}` and `{:catch}` rebind the names of the scope they sit in.
func (t *svelteScopeTracker) rebindBlock(block string, expression string) {
	if t.overflowDepth > 0 {
		t.recordOverflowNames(svelteScopeNames(block, expression))
		return
	}
	if len(t.scopes) == 0 {
		return
	}
	scope := t.scopes[len(t.scopes)-1]
	hadNames := scope.names.Len() > 0
	scope.names = jskit.NewSet(svelteScopeNames(block, expression)...)
	if hadNames || scope.names.Len() > 0 {
		t.ambientStale = true
	}
}

// recordOverflowNames: an overflow block's bindings still shadow imported helpers in the bindings inside it, so keep
// the names. Past the budget a name may be missing, so mark the scope unknown: a URL binding there is reported instead
// of suppressed.
func (t *svelteScopeTracker) recordOverflowNames(names []string) {
	if t.overflowNamesFull {
		return
	}
	for _, name := range names {
		if t.overflowNames.Has(name) {
			continue
		}
		if t.overflowNames.Len() >= maxOverflowNames {
			t.overflowNamesFull = true
			t.overflowNames.Add(UnknownVueBinding)
			t.ambientStale = true
			return
		}
		t.overflowNames.Add(name)
		t.ambientStale = true
	}
}

// observeContentBlock handles the `{@...}` markers: `{@const}` binds names, `{@html}` hands its expression to the
// observer.
func (t *svelteScopeTracker) observeContentBlock(at int, block string, expression string, context *svelteBraceContext) {
	if block == "const" {
		t.declareConst(expression, context)
	} else if block == "html" && expression != "" {
		t.reportHtml(at, expression, context)
	}
}

func (t *svelteScopeTracker) declareConst(expression string, context *svelteBraceContext) {
	// A `{@const}` past the nesting limit belongs to the overflow region: keep its names there so they stop
	// shadowing when that region closes instead of leaking into the root scope for the whole file.
	if t.overflowDepth > 0 {
		t.recordOverflowNames(bindingNames(expression))
		return
	}
	stack := *context.stack
	var blockScope *svelteScope
	if len(t.scopes) > 0 {
		blockScope = t.scopes[len(t.scopes)-1]
	}
	localScope := t.rootNames
	if len(stack) > 1 {
		localScope = t.topFrame(stack).scopedNames
	}
	names := localScope
	if blockScope != nil && blockScope.elementDepth == len(stack) {
		names = blockScope.names
	}
	previousSize := names.Len()
	for _, name := range bindingNames(expression) {
		names.Add(name)
	}
	if names.Len() != previousSize {
		t.ambientStale = true
	}
}

func (t *svelteScopeTracker) reportHtml(at int, expression string, context *svelteBraceContext) {
	if context.observers == nil || context.observers.RawHtml == nil {
		return
	}
	position := context.lineAndColumn(at)
	context.observers.RawHtml(RawHtmlBinding{
		Expression: &expression,
		Line:       position.Line,
		Column:     position.Column,
		Scopes:     t.htmlScopes(*context.stack),
	})
}

func (t *svelteScopeTracker) htmlScopes(stack []*openElement) []*jskit.Set[string] {
	scopes := []*jskit.Set[string]{t.rootNames}
	for _, frame := range stack {
		scopes = append(scopes, frame.scopedNames)
	}
	for _, scope := range t.scopes {
		scopes = append(scopes, scope.names)
	}
	return append(scopes, t.overflowNames)
}

func (t *svelteScopeTracker) topFrame(stack []*openElement) *openElement {
	return stack[len(stack)-1]
}
