package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// renderedPart is a part of the page as the search for another control sees it: what has to hold for it to render
// inside the nearest part it shares with the other one.
type renderedPart struct {
	terms []string
	// loopNames are what a loop on the way hands out; inLoop also covers a loop that hands out nothing.
	loopNames []string
	inLoop    bool
	// known is false when something on the way decides by itself whether the part renders.
	known bool
}

type jsxNodesKey struct{}

// jsxNodes maps where each JSX element starts to its node, collected once per document.
func jsxNodes(context *RuleContext) map[int]*ast.Node {
	return context.Document.Memo(jsxNodesKey{}, func() any {
		nodes := map[int]*ast.Node{}
		file := componentFile(context)
		if file == nil {
			return nodes
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsJsxElement(node) || ast.IsJsxSelfClosingElement(node) {
				nodes[tsx.Start(file, node)] = node
			}
		})
		return nodes
	}).(map[int]*ast.Node)
}

// renderedParts compares where two elements render. Both are unknown when they do not belong to the same piece of
// markup, since the names in their handlers may then differ.
func renderedParts(first, second *template.MarkupElement, firstPath, secondPath []*template.MarkupElement, context *RuleContext) (renderedPart, renderedPart) {
	document := context.Document
	if isScriptFile(document.File) {
		nodes := jsxNodes(context)
		return jsxParts(nodes[offsetOf(first, document)], nodes[offsetOf(second, document)])
	}
	if len(secondPath) > len(firstPath) && secondPath[len(firstPath)] == first {
		// What the first asks for or repeats counts for everything inside it.
		return renderedPart{known: true}, templatePart(second, secondPath, len(firstPath)+1, document)
	}
	shared := sharedSteps(firstPath, secondPath)
	firstPart, secondPart := templatePart(first, firstPath, shared, document), templatePart(second, secondPath, shared, document)
	if strings.HasSuffix(document.File, ".html") {
		// The tags of a server template pair up, so without one between the two both stand in the same blocks.
		start, end := offsetOf(first, document), offsetOf(second, document)
		secondPart.known = secondPart.known && !anyBetween(blocksOf(document).server, min(start, end), max(start, end))
	}
	return firstPart, secondPart
}

// sharedSteps counts the parts around both elements, where a path may end with the other element itself.
func sharedSteps(first, second []*template.MarkupElement) int {
	shared := 0
	for shared < min(len(first), len(second)) && first[shared] == second[shared] {
		shared++
	}
	return shared
}

func jsxParts(first, second *ast.Node) (renderedPart, renderedPart) {
	if first == nil || second == nil {
		return renderedPart{}, renderedPart{}
	}
	around := ast.FindAncestor(first, func(node *ast.Node) bool {
		return node.Pos() <= second.Pos() && second.End() <= node.End()
	})
	if around == nil || !ast.IsJsxElement(around) && !ast.IsJsxFragment(around) {
		return renderedPart{}, renderedPart{}
	}
	return jsxPart(first, around), jsxPart(second, around)
}

// termsAround are the conditions under which the element renders at all, as far as they can be read.
func termsAround(element *template.MarkupElement, context *RuleContext) []string {
	document := context.Document
	if !isScriptFile(document.File) {
		return templatePart(element, context.Ancestors, 0, document).terms
	}
	node := jsxNodes(context)[offsetOf(element, document)]
	if node == nil {
		return nil
	}
	return jsxPart(node, ast.FindAncestor(node, ast.IsFunctionLike)).terms
}

// jsxPart climbs from the element to the markup around both and collects the conditions on the way.
func jsxPart(node, around *ast.Node) renderedPart {
	part := renderedPart{known: true}
	source := ast.GetSourceFileOfNode(node).Text()
	for ; node != around; node = node.Parent {
		parent := node.Parent
		switch {
		case parent == nil:
			return renderedPart{}
		case parent == around && ast.IsFunctionLike(around):
		case ast.IsJsxElement(parent) || ast.IsJsxFragment(parent) || ast.IsJsxExpression(parent) || ast.IsParenthesizedExpression(parent):
		case isConjunction(parent) && parent.AsBinaryExpression().Right == node:
			part.terms = append(part.terms, termsOf(source, parent.AsBinaryExpression().Left)...)
		case ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().WhenTrue == node:
			part.terms = append(part.terms, termsOf(source, parent.AsConditionalExpression().Condition)...)
		case ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().WhenFalse == node:
			part.terms = append(part.terms, oppositeTerms(source, parent.AsConditionalExpression().Condition)...)
		case ast.IsFunctionLike(parent):
			part.inLoop = true
			part.loopNames = append(part.loopNames, boundNames(parent)...)
		case isShownSlot(parent) || ast.IsJsxAttributes(parent) || ast.IsJsxOpeningElement(parent) || ast.IsJsxSelfClosingElement(parent):
		case ast.IsJsxAttribute(parent):
			// The component decides, but the names on the way still count.
			part.known = false
		case !part.inLoop:
			part.known = false
		}
	}
	return part
}

// boundNames are the parameters and variables of a function, each of which may hide a name from outside.
func boundNames(function *ast.Node) []string {
	var names []string
	tsx.ForEachDescendant(function, func(node *ast.Node) {
		if ast.IsParameterDeclaration(node) || ast.IsVariableDeclaration(node) || ast.IsBindingElement(node) {
			if name := declaredIdentifier(node); name != "" {
				names = append(names, name)
			}
		}
	})
	return names
}

var conditionDirective = regexp.MustCompile(`\s(?:v-(if|else-if|show)|\*ng(If))\s*=\s*(?:"([^"]*)"|'([^']*)')`)
var elseDirective = regexp.MustCompile(`\sv-else(?:-if)?(?:[\s=/>])`)
var ifDirective = regexp.MustCompile(`\sv-(?:else-)?if\s*=`)
var repeatDirective = regexp.MustCompile(`\s(?:v-for|x-for|\*ngFor)\s*=`)

// Conditions that this file does not read: Alpine and AngularJS directives.
var unreadDirective = regexp.MustCompile(`\s(?:x-(?:show|if)|ng-(?:if|show|hide|repeat|switch-when)|\[(?:hidden|ngIf)\])\s*=`)

// templatePart reads the directives on the element and on the parts around it, down from the shared one.
func templatePart(element *template.MarkupElement, path []*template.MarkupElement, shared int, document *template.MarkupDocument) renderedPart {
	part := renderedPart{known: true}
	steps := append(slices.Clone(path), element)
	from := 0
	if shared > 0 {
		from = offsetOf(steps[shared-1], document)
	}
	part.known = !blocksOf(document).entersBlock(from, offsetOf(element, document))
	for index := shared; index < len(steps); index++ {
		step := steps[index]
		siblings := document.Roots
		if index > 0 {
			siblings = steps[index-1].Children
		}
		tag := writtenOpeningTag(step, document)
		if tag == "" || unreadDirective.MatchString(tag) {
			return renderedPart{}
		}
		if repeatDirective.MatchString(tag) {
			part.inLoop = true
			part.loopNames = append(part.loopNames, loopNames(step, document)...)
		}
		terms, known := directiveTerms(step, siblings, tag, document)
		part.known = part.known && known
		part.terms = append(part.terms, terms...)
	}
	return part
}

var templateTag = regexp.MustCompile(`<(/?)(?:template|ng-container|ng-template)\b(?:[^<>"']|"[^"]*"|'[^']*')*>`)

// A template without a directive or a slot never renders, and one for the bubble of a tooltip only while that is open.
var conditionalTemplate = regexp.MustCompile(`^<ng-template|^<template>|\s(?:v-(?:if|else|for)|\*ng|\[ng|x-if|x-for|(?:#|v-slot:)(?:content|title|overlay|dropdown|popup|popover|menu)\b)`)
var blockStart = regexp.MustCompile(`@(?:if|else|for|switch|case|default|defer|empty)\b[^{}]*\{|\{[#:](?:if|else|each|await|then|catch|key|snippet)\b`)

// writtenBlocks are where a document's blocks and templates stand, found once: many elements ask about long stretches.
type writtenBlocks struct {
	blocks    []int
	server    []int
	templates []templateMark
}

type templateMark struct {
	at                  int
	closes, conditional bool
}

type writtenBlocksKey struct{}

func blocksOf(document *template.MarkupDocument) *writtenBlocks {
	return document.Memo(writtenBlocksKey{}, func() any {
		found := &writtenBlocks{}
		if !strings.HasSuffix(document.File, ".vue") {
			found.blocks = startsOf(blockStart, document.Text)
		}
		if strings.HasSuffix(document.File, ".html") {
			found.server = startsOf(serverBlock, document.Text)
		}
		for index, at := range templateTag.FindAllStringSubmatchIndex(document.Text, -1) {
			tag := document.Text[at[0]:at[1]]
			// The outermost template of a Vue file is the page itself.
			isPage := index == 0 && strings.HasSuffix(document.File, ".vue") && tag == "<template>"
			if !strings.HasSuffix(tag, "/>") {
				found.templates = append(found.templates, templateMark{at[0], at[3] > at[2], !isPage && conditionalTemplate.MatchString(tag)})
			}
		}
		return found
	}).(*writtenBlocks)
}

func startsOf(pattern *regexp.Regexp, text string) []int {
	var starts []int
	for _, match := range pattern.FindAllStringIndex(text, -1) {
		starts = append(starts, match[0])
	}
	return starts
}

// anyBetween looks for one of the sorted offsets in the stretch.
func anyBetween(offsets []int, start, end int) bool {
	next, _ := slices.BinarySearch(offsets, start)
	return next < len(offsets) && offsets[next] < end
}

// entersBlock reports a condition or loop that stands outside the tags: the parser takes these out of the tree. The
// stretch leads from the shared part to the element, so a block may also have ended in it; that is not told apart.
func (written *writtenBlocks) entersBlock(start, end int) bool {
	if anyBetween(written.blocks, start, end) {
		return true
	}
	first, _ := slices.BinarySearchFunc(written.templates, start, func(mark templateMark, at int) int { return mark.at - at })
	var open []templateMark
	for _, mark := range written.templates[first:] {
		switch {
		case mark.at >= end:
			return slices.ContainsFunc(open, isConditionalMark)
		case !mark.closes:
			open = append(open, mark)
		case len(open) > 0:
			open = open[:len(open)-1]
		}
	}
	return slices.ContainsFunc(open, isConditionalMark)
}

func isConditionalMark(mark templateMark) bool { return mark.conditional }

func directiveTerms(step *template.MarkupElement, siblings []*template.MarkupElement, tag string, document *template.MarkupDocument) ([]string, bool) {
	var terms []string
	for _, directive := range conditionDirective.FindAllStringSubmatch(tag, -1) {
		condition := directive[3] + directive[4]
		if directive[2] != "" {
			condition, _, _ = strings.Cut(condition, ";")
		}
		read, parsed := conditionTerms(condition, true)
		if !parsed {
			return nil, false
		}
		terms = append(terms, read...)
	}
	if !elseDirective.MatchString(tag) {
		return terms, true
	}
	// The branches before this one have all failed.
	for index := slices.Index(siblings, step) - 1; index >= 0; index-- {
		before := writtenOpeningTag(siblings[index], document)
		if !ifDirective.MatchString(before) {
			return nil, false
		}
		for _, directive := range conditionDirective.FindAllStringSubmatch(before, -1) {
			failed, parsed := conditionTerms(directive[3]+directive[4], false)
			if !parsed || directive[1] == "show" {
				return nil, false
			}
			terms = append(terms, failed...)
		}
		if !elseDirective.MatchString(before) {
			return terms, true
		}
	}
	return nil, false
}
