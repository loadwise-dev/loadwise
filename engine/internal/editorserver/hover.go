package editorserver

// Markdown hovers, the one-line recommendations beside a flagged line, and the exact one-line fix offered as a
// completion.

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

const sentenceEnds = ".!?"

// abbreviationEnds reports a trailing "e.g." or "i.e." that no letter precedes.
func abbreviationEnds(text string) bool {
	if len(text) < 4 {
		return false
	}
	ending := strings.ToLower(text[len(text)-4:])
	if ending != "e.g." && ending != "i.e." {
		return false
	}
	before, size := utf8.DecodeLastRuneInString(text[:len(text)-4])
	return size == 0 || !unicode.IsLetter(before)
}

// sentenceLines puts one sentence per line, which is easier to read in a tooltip. Code spans are kept whole.
func sentenceLines(text string) []string {
	var lines []string
	start, inCode := 0, false
	for index := 0; index < len(text); index++ {
		character := text[index]
		if character == '`' {
			inCode = !inCode
		} else if !inCode && strings.IndexByte(sentenceEnds, character) >= 0 && !abbreviationEnds(text[:index+1]) &&
			index+2 < len(text) && text[index+1] == ' ' &&
			(text[index+2] >= 'A' && text[index+2] <= 'Z' || text[index+2] == '`' || text[index+2] == '(') {
			lines = append(lines, text[start:index+1])
			start = index + 2
		}
	}
	lines = append(lines, text[start:])
	kept := []string{}
	for _, line := range lines {
		if line = jskit.Trim(line); line != "" {
			kept = append(kept, line)
		}
	}
	return kept
}

func readable(text string) string {
	lines := []string{}
	for _, line := range strings.Split(text, "\n") {
		lines = append(lines, sentenceLines(line)...)
	}
	return strings.Join(lines, "\n")
}

// escapeMarkdown shows finding text literally.
func escapeMarkdown(text string) string {
	var output strings.Builder
	for _, character := range text {
		if strings.ContainsRune("\\`*_{}[]()#+-.!|<>~", character) {
			output.WriteByte('\\')
		}
		output.WriteRune(character)
	}
	return output.String()
}

func paragraphs(text string) string {
	lines := strings.Split(readable(text), "\n")
	for index, line := range lines {
		lines[index] = escapeMarkdown(line)
	}
	return strings.Join(lines, "\n\n")
}

const (
	previewWidth  = 64
	previewNote   = "Code wraps for display. Apply the fix to keep the original formatting."
	manualFixNote = "_Manual fix — no one-click autofix is available for this finding._"
)

// previewLines inserts display breaks without dropping whitespace or altering the workspace edit.
func previewLines(code string) (string, bool) {
	var lines []string
	wrapped := false
	for _, sourceLine := range jskit.SplitLines(code) {
		line := strings.ReplaceAll(sourceLine, "\t", "    ")
		for jskit.Length(line) > previewWidth {
			wrapped = true
			prefix := line[:byteAt(line, previewWidth)]
			separator := 0
			if cut := strings.LastIndexFunc(prefix, breaksAfter); cut >= 0 {
				separator = jskit.Length(prefix[:cut]) + 1
			}
			width := previewWidth
			// A surrogate pair split at the width stays on the next line.
			if jskit.Length(prefix) < previewWidth {
				width = previewWidth - 1
			}
			end := width
			if separator >= previewWidth/2 {
				end = separator
			}
			cut := byteAt(line, end)
			lines = append(lines, line[:cut])
			line = line[cut:]
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), wrapped
}

func breaksAfter(character rune) bool {
	return jskit.IsWhitespace(character) || character == ',' || character == ';' || character == ')'
}

func codeBlock(code, language string) (string, bool) {
	preview, wrapped := previewLines(code)
	longest, run := 2, 0
	for _, character := range preview {
		if character != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	fence := strings.Repeat("`", longest+1)
	label := language
	if strings.ContainsFunc(language, func(character rune) bool {
		return !(character == '_' || character == '+' || character == '.' || character == '-' ||
			character < utf8.RuneSelf && (unicode.IsLetter(character) || unicode.IsDigit(character)))
	}) {
		label = ""
	}
	return fence + label + "\n" + preview + "\n" + fence, wrapped
}

func comparisonMarkdown(compared *comparison, example *fixExample, languageID string) []string {
	before, adjusted := codeBlock(compared.before, languageID)
	parts := []string{"**What to change**"}
	if compared.inline != "" {
		parts = append(parts, paragraphs(compared.inline))
	}
	heading := "**Flagged line**"
	if compared.kind == "source" {
		heading = "**Current code**"
	}
	parts = append(parts, heading, before)
	if compared.kind != "review" {
		language := compared.language
		if language == "" {
			language = languageID
			if compared.kind != "source" && example != nil {
				language = example.Language
			}
		}
		after, wrapped := codeBlock(compared.after, language)
		heading = "**Illustrative replacement**"
		if compared.kind == "source" {
			heading = "**Suggested replacement**"
		}
		parts = append(parts, heading, after)
		adjusted = adjusted || wrapped
	}
	if adjusted {
		parts = append(parts, previewNote)
	}
	return parts
}

// recipePreview suggests commands for built-in recipes only: reports can come from a project CLI.
func recipePreview(name string) string {
	if name == "verified-private-types" {
		return "npx loadwise fix --all --recipe verified-private-types --dry-run"
	}
	return ""
}

func hoverMarkdown(languageID string, anchored *anchor, docsHref string, example *fixExample, compared *comparison) string {
	review := ""
	if compared == nil {
		review = findingReview(anchored.suggestion, example)
		if review == "" && example != nil {
			review = example.Inline
		}
	}
	if compared == nil && example == nil && anchored.message == "" && review == "" {
		return ""
	}
	ruleName := escapeMarkdown(anchored.ruleID)
	title := ruleName
	if docsHref != "" {
		title = "[" + ruleName + "](" + docsHref + ")"
	}
	parts := []string{"**" + title + "**", "**Why this was flagged**", paragraphs(anchored.message)}
	if compared != nil {
		parts = append(parts, comparisonMarkdown(compared, example, languageID)...)
	} else if example != nil || review != "" {
		parts = append(parts, "**What to change**")
		if review != "" {
			parts = append(parts, paragraphs(review))
		}
		if example != nil {
			alternative, adjusted := codeBlock(example.Code, example.Language)
			parts = append(parts, "**Illustrative replacement**", alternative)
			if adjusted {
				parts = append(parts, previewNote)
			}
		}
	}
	note := ""
	if compared != nil {
		note = compared.note
	} else if example != nil {
		note = example.Note
	}
	if note != "" {
		parts = append(parts, "**Follow-up**", paragraphs(note))
	}
	if anchored.fix == nil {
		if preview := recipePreview(anchored.suggestedRecipe); preview != "" {
			parts = append(parts, "**Recipe** · Preview project-wide changes for review with `"+preview+"`.")
		} else if compared == nil || compared.kind != "source" {
			parts = append(parts, manualFixNote)
		}
	}
	return strings.Join(parts, "\n\n")
}

const (
	replacementSourceLimit = 1024
	firstCircledNumber     = 0x2460
	circledNumberCount     = 20
)

func singleLineReplacement(compared *comparison) string {
	if compared == nil || compared.kind != "source" || strings.Contains(compared.before, "\n") ||
		jskit.Length(compared.after) > replacementSourceLimit {
		return ""
	}
	// Generated explanation comments are useful in the full preview. Only show the replacement code inline.
	lines := jskit.SplitLines(jskit.Trim(compared.after))
	for len(lines) > 0 && strings.HasPrefix(strings.TrimLeftFunc(lines[0], jskit.IsWhitespace), "//") {
		lines = lines[1:]
	}
	if len(lines) != 1 {
		return ""
	}
	return jskit.Trim(lines[0])
}

type recommendation struct {
	replacement, advice string
}

func recommendationOf(anchored *anchor, compared *comparison, example *fixExample, currentLine *string) recommendation {
	replacement := ""
	if compared != nil && currentLine != nil && jskit.Trim(compared.before) == jskit.Trim(*currentLine) {
		replacement = singleLineReplacement(compared)
	}
	if replacement != "" && (currentLine == nil || replacement != jskit.Trim(*currentLine)) {
		return recommendation{replacement: replacement}
	}
	advice := findingReview(anchored.suggestion, example)
	if advice == "" && compared != nil {
		advice = compared.inline
	}
	if advice == "" && example != nil {
		advice = example.Inline
	}
	if advice == "" {
		advice = anchored.message
	}
	return recommendation{advice: advice}
}

// adviceSentences: the first sentence says why the line was flagged; the remaining sentences are the steps.
func adviceSentences(advice string) (string, []string) {
	var sentences []string
	for _, line := range strings.Split(advice, "\n") {
		for _, sentence := range sentenceLines(line) {
			sentences = append(sentences, findingReview(sentence, nil))
		}
	}
	steps := []string{}
	if len(sentences) == 0 {
		return "", steps
	}
	for _, step := range sentences[1:] {
		if step != "" {
			steps = append(steps, step)
		}
	}
	return sentences[0], steps
}

// text is what the inlay hint shows: the replacement, or the advice with its steps numbered.
func (r recommendation) text() string {
	if r.replacement != "" {
		return r.replacement
	}
	reason, steps := adviceSentences(r.advice)
	parts := []string{reason}
	for index, step := range steps {
		marker := "(" + strconv.Itoa(index+1) + ")"
		if index < circledNumberCount {
			marker = string(rune(firstCircledNumber + index))
		}
		parts = append(parts, marker+" "+step)
	}
	return strings.Join(parts, "  ")
}

func recommendationLabel(status, text string, additional int) string {
	suffix := ""
	if additional > 0 {
		suffix = " +" + strconv.Itoa(additional)
	}
	// Inlay labels stay on one logical line. The editor can soft-wrap them to fit its viewport.
	return status + " · " + findingReview(text, nil) + suffix
}

type lineRecommendation struct {
	at             position
	recommendation recommendation
	ruleIDs        []string
	sections       []string
	findingCount   int
	fixes          []*publishedFinding
	preview        string
}

func appendNew(values []string, value string) []string {
	if slices.Contains(values, value) {
		return values
	}
	return append(values, value)
}

// recommendationsByLine is one row per flagged line, in line order. Without a visible range the whole document is
// covered.
func recommendationsByLine(document *editorDocument, entries []*publishedFinding, root string, visible *textRange) []*lineRecommendation {
	byLine := map[int]*lineRecommendation{}
	rows := []*lineRecommendation{}
	for _, entry := range entries {
		issue, found := currentIssueRange(document, entry, root, nil)
		if !found || issue.Start.Line >= document.lineCount() {
			continue
		}
		line := issue.Start.Line
		at := position{line, jskit.Length(document.line(line))}
		existing := byLine[line]
		if existing == nil && visible != nil && !rangeContains(*visible, at) {
			continue
		}
		example, compared := examplesFor(document, issue, entry.anchor)
		var current *string
		if !document.isDirty {
			text := document.line(line)
			current = &text
		}
		recommended := recommendationOf(entry.anchor, compared, example, current)
		if recommended.text() == "" {
			continue
		}
		// Only ranged inlay hints need a tooltip. Comment boxes render the structured rows directly.
		section := ""
		if visible != nil {
			if section = hoverMarkdown(document.languageID, entry.anchor, entry.docsHref(), example, compared); section == "" {
				continue
			}
		}
		row := existing
		if row == nil {
			row = &lineRecommendation{at: at, recommendation: recommended}
		}
		row.findingCount++
		row.ruleIDs = appendNew(row.ruleIDs, entry.anchor.ruleID)
		if section != "" {
			row.sections = appendNew(row.sections, section)
		}
		if entry.anchor.fix != nil {
			// A single Tab action must describe the actual fix, even if a manual finding arrived first.
			if len(row.fixes) == 0 {
				row.recommendation = recommended
			}
			row.fixes = append(row.fixes, entry)
			row.preview = ""
		} else if len(row.fixes) == 0 && row.preview == "" {
			row.preview = recipePreview(entry.anchor.suggestedRecipe)
			if row.preview != "" {
				row.recommendation = recommendation{advice: entry.anchor.message}
			}
		}
		if existing == nil {
			byLine[line] = row
			rows = append(rows, row)
		}
	}
	slices.SortStableFunc(rows, func(left, right *lineRecommendation) int { return left.at.Line - right.at.Line })
	return rows
}

func fixLabel(fixes []*publishedFinding, preview string, tabAutofix bool) string {
	if len(fixes) == 0 {
		if preview != "" {
			return "Recipe"
		}
		return "Manual fix"
	}
	if len(fixes) != 1 {
		return "Quick Fix"
	}
	fix := fixes[0].anchor.fix
	// The extension verifies the actual Quick Fix before taking over Tab.
	if tabAutofix {
		if fix.RequiresExplicitSelection {
			return "Tab to review"
		}
		return "Tab to fix"
	}
	if fix.RequiresReview {
		return "Review fix"
	}
	return "Quick Fix"
}

func inlayHints(document *editorDocument, entries []*publishedFinding, visible textRange, root string, tabAutofix bool) []inlayHint {
	hints := []inlayHint{}
	for _, row := range recommendationsByLine(document, entries, root, &visible) {
		hints = append(hints, inlayHint{
			Position:     row.at,
			Label:        recommendationLabel(fixLabel(row.fixes, row.preview, tabAutofix), row.recommendation.text(), row.findingCount-1),
			PaddingLeft:  true,
			PaddingRight: true,
			Tooltip:      markup{"markdown", strings.Join(row.sections, "\n\n---\n\n")},
		})
	}
	return hints
}

type recommendationRow struct {
	Line          int      `json:"line"`
	RuleIDs       []string `json:"ruleIds"`
	Status        string   `json:"status"`
	Replacement   string   `json:"replacement"`
	Reason        string   `json:"reason"`
	Steps         []string `json:"steps"`
	OtherFindings int      `json:"otherFindings"`
}

// recommendationRows is the structured form of the recommendation boxes.
func recommendationRows(document *editorDocument, entries []*publishedFinding, root string, tabAutofix bool) []recommendationRow {
	rows := []recommendationRow{}
	for _, row := range recommendationsByLine(document, entries, root, nil) {
		reason, steps := "", []string{}
		if row.recommendation.replacement == "" {
			reason, steps = adviceSentences(row.recommendation.advice)
		}
		if row.preview != "" {
			steps = append(steps, "Preview project-wide changes for review with `"+row.preview+"`.")
		}
		rows = append(rows, recommendationRow{Line: row.at.Line, RuleIDs: row.ruleIDs,
			Status: fixLabel(row.fixes, row.preview, tabAutofix), Replacement: row.recommendation.replacement,
			Reason: reason, Steps: steps, OtherFindings: row.findingCount - 1})
	}
	return rows
}

type inlineFix struct {
	InsertText string    `json:"insertText"`
	FilterText string    `json:"filterText"`
	Range      textRange `json:"range"`
}

func exactInlineFix(fix *workspaceFix, document *editorDocument, at position, original string) *inlineFix {
	if fix == nil || fix.RequiresReview || fix.RequiresExplicitSelection || fix.SourceSnapshot != nil || len(fix.Changes) != 1 {
		return nil
	}
	change := fix.Changes[0]
	if change.Create || change.Line != at.Line+1 || change.Before != original {
		return nil
	}
	key := fileKey(change.Filename)
	if key != fileKey(document.filename) {
		return nil
	}
	if fix.SavedHashes != nil && fix.SavedHashes[key] != documentHash(document) {
		return nil
	}
	insert := strings.ReplaceAll(strings.ReplaceAll(change.After, "\r\n", "\n"), "\n", document.eol)
	if insert == "" || insert == original {
		return nil
	}
	return &inlineFix{insert, original, textRange{position{at.Line, 0}, position{at.Line, jskit.Length(original)}}}
}

func inlineFixAt(document *editorDocument, entries []*publishedFinding, at position) *inlineFix {
	if document.isDirty || at.Line < 0 || at.Line >= document.lineCount() {
		return nil
	}
	original := document.line(at.Line)
	if jskit.Trim(original) == "" || at.Character < jskit.Length(indentOf(original)) || at.Character > jskit.Length(original) {
		return nil
	}
	var result *inlineFix
	for _, entry := range entries {
		if entry.diagnostic.Range.Start.Line != at.Line || entry.anchor.line != at.Line+1 {
			continue
		}
		candidate := exactInlineFix(entry.anchor.fix, document, at, original)
		if candidate == nil {
			continue
		}
		if result != nil && result.InsertText != candidate.InsertText {
			return nil
		}
		result = candidate
	}
	return result
}

func suggestFix(fix *inlineFix) map[string]any {
	const completionText = 1
	return map[string]any{
		"label": "Apply Loadwise fix", "kind": completionText, "filterText": fix.FilterText, "sortText": "~loadwise",
		"textEdit": textEdit{fix.Range, fix.InsertText},
	}
}
