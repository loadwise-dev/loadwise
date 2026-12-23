package analysis

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

// A licence alone can apply to the whole project. Require a source permalink and an
// explicit attribution, or instructions that framework updates replace this file.
var upstreamSource = regexp.MustCompile(`(?i)\b(?:taken|copied) from:?\s+https?://\S+/blob/[0-9a-f]{40}/\S+`)

func documentedUpstreamCopy(file *ast.SourceFile) bool {
	header := file.Text()[:min(len(file.Text()), generatedHeaderLength)]
	if !strings.Contains(header, "/blob/") && !strings.Contains(header, "overwritten") {
		return false
	}
	var end int
	for comment := range scanner.GetLeadingCommentRanges(nil, header, 0) {
		end = comment.End()
	}
	comments := strings.ReplaceAll(header[:end], "// ", "")
	return (strings.Contains(comments, "Copyright") && upstreamSource.MatchString(comments)) ||
		(strings.Contains(comments, "not to edit this file") && strings.Contains(comments, "overwritten when updating"))
}

var generationNotice = regexp.MustCompile(`(?i)^(?:(?:this )?(?:file|code) (?:is |was )?)?(?:auto[- ]?|automatically )?generated\b(?: (?:file|code))?(?: by [^\n]+?)?[\s.,:;!-]+do not (?:edit|modify)\b`)

func emittedScript(header string) bool {
	start := strings.TrimSpace(header)
	// Older wasm-bindgen output starts with the JS object heap and its free list.
	if rest, ok := strings.CutPrefix(start, "let wasm;"); ok {
		return strings.HasPrefix(strings.TrimSpace(rest), "const heap = new Array(") &&
			strings.Contains(rest, "heap.push(undefined, null, true, false);") &&
			strings.Contains(rest, "let heap_next = heap.length;") &&
			strings.Contains(rest, "let WASM_VECTOR_LEN = 0;")
	}
	if strings.HasPrefix(start, "var __defProp = Object.defineProperty;") {
		return strings.Contains(header, "var __getOwnPropNames = Object.getOwnPropertyNames;") &&
			(strings.Contains(header, "var __esm = ") || strings.Contains(header, "var __commonJS = "))
	}
	if strings.HasPrefix(start, "class ") {
		return strings.Contains(header, "__destroy_into_raw()") && strings.Contains(header, "this.__wbg_ptr") &&
			strings.Contains(header, "wasm.__wbg_")
	}
	if strings.HasPrefix(start, "/") {
		for comment := range scanner.GetLeadingCommentRanges(nil, header, 0) {
			if generationNotice.MatchString(strings.TrimLeft(header[comment.Pos():comment.End()], "/* \r\n\t")) {
				return true
			}
		}
	}
	return false
}

var versionedBuild = regexp.MustCompile(`Version: [^\s(]+\([0-9a-f]{40}\)`)
var compiledClass = regexp.MustCompile(`^\s*var [\w$]+ = class\b`)

// A source label alone can be an example. Look for repeated TypeScript module
// boundaries on actual class assignments in a JavaScript bundle.
func labeledBundle(source *ast.SourceFile, header string) bool {
	if strings.HasPrefix(header, "/*!") {
		banner, rest, closed := strings.Cut(header, "*/")
		return closed && strings.Contains(banner, "Copyright") && versionedBuild.MatchString(banner) &&
			strings.Contains(banner, "/LICENSE") && strings.HasPrefix(strings.TrimSpace(rest), "// src/")
	}
	if !strings.HasPrefix(header, "// src/") || !strings.HasSuffix(source.FileName(), ".js") {
		return false
	}
	var first string
	for _, statement := range source.Statements.Nodes {
		if statement.End() > len(header) {
			break
		}
		for comment := range scanner.GetLeadingCommentRanges(nil, header, statement.Pos()) {
			label := header[comment.Pos():comment.End()]
			if !strings.HasPrefix(label, "// src/") || !strings.HasSuffix(label, ".ts") ||
				!compiledClass.MatchString(header[comment.End():statement.End()]) {
				continue
			}
			if first != "" && first != label {
				return true
			}
			first = label
		}
	}
	return false
}

// Keep findings inspectable with --all-findings. Even in a bundle, only style
// and size diagnostics belong to the emitter, not every project rule.
func ContextualizeEmittedStyle(source *ast.SourceFile, findings []*rule.Finding) {
	if len(findings) == 0 {
		return
	}
	header := source.Text()[:min(len(source.Text()), generatedHeaderLength)]
	if !emittedScript(header) && !labeledBundle(source, header) {
		return
	}
	for _, finding := range findings {
		if finding.String("contextualReason") != "" {
			continue
		}
		switch finding.RuleID() {
		case "high-branch-complexity", "deep-control-flow", "large-class", "long-parameter-list", "large-module",
			"var-declaration", "arguments-object", "ts-suppression-without-reason":
			finding.Set("contextualReason", "This file contains generated code. Review the generator or original source.")
		}
	}
}
