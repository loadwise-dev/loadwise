// Package serviceloops holds the site-fix builders for service-query-in-loop.
package serviceloops

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var typedExtensionsRe = jsre.MustCompile(`\.[cm]?tsx?$`, "i")

// Builders returns the site-fix builders ported by this package.
func Builders() sitefix.Registry {
	return sitefix.Registry{
		"service-query-in-loop": serviceLoopFix,
	}
}

func serviceLoopFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return nil
	}
	if result := batchedFix(input, call); result != nil {
		return result
	}
	return concurrentFix(input, call)
}

func insertMethod(source *ast.SourceFile, callee calleeHelper, batchName string, lines []string) sitefix.Edit {
	end := callee.declaration.End()
	return sitefix.Edit{
		Start:   end,
		End:     end,
		NewText: "\n\n" + strings.Replace(strings.Join(lines, "\n"), "BATCH_NAME", batchName, 1),
	}
}

type fileEditsEntry struct {
	file  string
	edits []sitefix.Edit
}

type fileEditsMap struct {
	entries []fileEditsEntry
	index   map[string]int
}

func newFileEditsMap() *fileEditsMap {
	return &fileEditsMap{index: map[string]int{}}
}

func (m *fileEditsMap) add(file string, edits []sitefix.Edit) {
	if idx, ok := m.index[file]; ok {
		m.entries[idx].edits = append(m.entries[idx].edits, edits...)
		return
	}
	m.index[file] = len(m.entries)
	m.entries = append(m.entries, fileEditsEntry{file: file, edits: slices.Clone(edits)})
}

func (m *fileEditsMap) targets() []sitefix.Target {
	targets := make([]sitefix.Target, len(m.entries))
	for i, entry := range m.entries {
		targets[i] = sitefix.Target{File: entry.file, Edits: entry.edits}
	}
	return targets
}

func batchedFix(input sitefix.Input, call *ast.Node) *sitefix.Result {
	source := input.File.Source
	findingFile, ok := input.Finding.Get("file").(string)
	if !ok {
		return nil
	}
	message, _ := input.Finding.Get("message").(string)
	family := clientFamily(message)
	if family == "" {
		return nil
	}
	name := fixkit.TextOf(source, call.Expression())
	if ast.IsPropertyAccessExpression(call.Expression()) {
		name = call.Expression().AsPropertyAccessExpression().Name().Text()
	}
	related := relatedLocations(input.Finding)
	if len(related) != 1 {
		return nil
	}
	callee := directCallee(related, name, input.Load)
	if callee == nil {
		return nil
	}
	calleeSource := callee.file.Source
	crossFile := ast.IsFunctionDeclaration(callee.declaration) && calleeSource != source
	typed := typedExtensionsRe.Test(calleeSource.FileName())
	read := planReadBatch(*callee, family, typed)
	var write *writePlan
	if read == nil {
		write = planWriteBatch(*callee, family, typed)
	}
	if read == nil && write == nil {
		return nil
	}
	site := promiseAllSite(source, call)
	if site == nil && write != nil {
		site = soleLoopSite(call)
	}
	if site == nil && read != nil && read.bare {
		site = prefetchSite(source, call)
	}
	if site == nil {
		return nil
	}
	varying := varyingArgument(call, site)
	if varying == nil || len(call.Arguments()) != len(tsx.Parameters(callee.declaration)) {
		return nil
	}
	itemIndex := varying.index
	if read != nil {
		itemIndex = read.itemIndex
	}
	if varying.index != itemIndex {
		return nil
	}
	var listName string
	if write != nil {
		if !slices.Contains(write.used, write.parameterNames[itemIndex]) {
			return nil
		}
		if site.kind == siteAll {
			outer := tsx.Parent(site.all)
			if awaited := awaitedStatement(site.all); awaited != nil {
				outer = tsx.Parent(awaited)
			}
			if outer == nil || !ast.IsExpressionStatement(outer) {
				return nil
			}
		}
		listName = pluralOf(write.parameterNames[itemIndex])
		if contains(callee.declaration, func(node *ast.Node) bool {
			return ast.IsIdentifier(node) && node.Text() == listName
		}) {
			return nil
		}
	} else {
		listName = read.listName
	}
	var lines []string
	if read != nil {
		lines = read.lines
	} else {
		lines = writeLines(*callee, write, itemIndex, listName)
	}
	if len(lines) == 0 {
		return nil
	}
	target := batchTarget(*callee, lines, write, itemIndex)
	if target == nil || (target.existing != nil && !callableFrom(target.existing, call)) {
		return nil
	}
	batch := target.name
	var imported []sitefix.Edit
	if crossFile {
		var ok bool
		imported, ok = crossFileImport(*callee, call, source, batch)
		if !ok {
			return nil
		}
	}
	siteEditList := siteEdits(source, site, batchedCall{call, batch, itemIndex}, varying.argument, read)
	if siteEditList == nil {
		return nil
	}
	editsByFile := newFileEditsMap()
	if len(imported) > 0 {
		combined := make([]sitefix.Edit, 0, len(imported)+len(siteEditList))
		combined = append(combined, imported...)
		combined = append(combined, siteEditList...)
		editsByFile.add(findingFile, combined)
	} else {
		editsByFile.add(findingFile, siteEditList)
	}
	if target.existing == nil {
		editsByFile.add(callee.file.Name, []sitefix.Edit{insertMethod(calleeSource, *callee, batch, lines)})
		if read != nil && read.needsIn {
			inEdits, ok := inImportEdit(calleeSource)
			if !ok {
				return nil
			}
			editsByFile.add(callee.file.Name, inEdits)
		}
	}
	return &sitefix.Result{
		Targets: editsByFile.targets(),
		Note:    batchNote(site, read, write, batch, target.existing != nil),
	}
}

// batchedCall is the per-item call a batch replaces: the batch's name and which argument becomes the list.
type batchedCall struct {
	call      *ast.Node
	batch     string
	itemIndex int
}

func siteEdits(
	source *ast.SourceFile,
	site *callSite,
	batched batchedCall,
	argument *ast.Node,
	read *readPlan,
) []sitefix.Edit {
	call, batch, itemIndex := batched.call, batched.batch, batched.itemIndex
	list := listExpression(source, site, argument)
	switch site.kind {
	case siteAll:
		return []sitefix.Edit{{
			Start:   fixkit.Start(source, site.all),
			End:     site.all.End(),
			NewText: batchCallText(source, call, batch, itemIndex, list),
		}}
	case siteLoop:
		start := fixkit.Start(source, site.loop)
		if fixkit.HasCommentBetween(source.Text(), start, site.loop.End()) {
			return nil
		}
		return []sitefix.Edit{{
			Start:   start,
			End:     site.loop.End(),
			NewText: "await " + batchCallText(source, call, batch, itemIndex, list) + ";",
		}}
	}
	if read == nil || !fixkit.IsPlainReference(unwrap(argument)) || !fixkit.IsPlainReference(unwrap(site.collection)) {
		return nil
	}
	itemNames := coresyntaxast.BindingNames(site.binding, nil)
	nonItem := jskit.NewSet(site.names.Values()...)
	for _, name := range itemNames.Values() {
		nonItem.Delete(name)
	}
	if references(argument, nonItem) {
		return nil
	}
	keys, ok := fixkit.FreshName(source, read.listName, nil)
	if !ok {
		return nil
	}
	byKey, ok := fixkit.FreshName(source, lastSegment(fixkit.TextOf(source, call.Expression()))+"ByKey", nil)
	if !ok {
		return nil
	}
	fallback := "[]"
	if read.single {
		fallback = "null"
	}
	lookup := byKey + ".get(" + fixkit.TextOf(source, argument) + ") ?? " + fallback
	parent := tsx.Parent(site.awaited)
	inline := "(" + lookup + ")"
	if parent != nil && (ast.IsVariableDeclaration(parent) || ast.IsReturnStatement(parent)) {
		inline = lookup
	}
	indentation := fixkit.IndentationAt(source.Text(), fixkit.Start(source, site.loop))
	prefetch := []string{
		"const " + keys + " = " + list + ";",
		"const " + byKey + " = new Map((await " + batchCallText(source, call, batch, itemIndex, keys) + ").map((result, index) => [" + keys + "[index], result]));",
	}
	anchor := site.loop
	if site.loop.Parent != nil && ast.IsLabeledStatement(site.loop.Parent) {
		anchor = site.loop.Parent
	}
	loopStart := fixkit.Start(source, anchor)
	return []sitefix.Edit{
		{
			Start:   loopStart,
			End:     loopStart,
			NewText: strings.Join(prefetch, "\n"+indentation) + "\n" + indentation,
		},
		{
			Start:   fixkit.Start(source, site.awaited),
			End:     site.awaited.End(),
			NewText: inline,
		},
	}
}

func batchNote(site *callSite, read *readPlan, write *writePlan, batch string, existing bool) string {
	verb := "Adds"
	if existing {
		verb = "Calls the existing"
	}
	if read != nil {
		timing := ""
		if site.kind == sitePrefetch {
			timing = " All keys are read before the loop, so rows the loop writes before reading them are not seen, and items the loop skips are still fetched."
		}
		return verb + " " + batch + "(): " + read.note + timing
	}
	detail := "entity listeners still run per row, "
	if strings.Contains(write.batchCall("x", "y"), "createMany") {
		detail = "createMany does not run nested writes or return the rows, "
	}
	return verb + " " + batch + "(), which writes all rows in one statement after the loop instead of one per item. The batch is all-or-nothing (a failing row no longer leaves the earlier rows written), " +
		detail + "and the rows are written when the loop would have finished."
}
