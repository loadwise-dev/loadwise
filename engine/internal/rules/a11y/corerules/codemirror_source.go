package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const codeMirrorReason = "CodeMirror hides this textarea and builds its own editor in its place, so a label here does not reach it. Check the name of that editor."

var scriptOpening = regexp.MustCompile(`(?i)<script\b[^>]*>`)

// replacedByCodeMirror: `CodeMirror.fromTextArea` takes this very textarea, found by its reference or its id, and no
// condition in the file can skip that call and leave the textarea in use.
func replacedByCodeMirror(element *template.MarkupElement, context *RuleContext) bool {
	if element.TagName != "textarea" {
		return false
	}
	sources := slices.DeleteFunc([]string{context.Document.Text, componentClass(context)}, func(source string) bool {
		return !strings.Contains(source, "CodeMirror.fromTextArea(")
	})
	if len(sources) == 0 {
		return false
	}
	var names, targets []string
	// The reference alone can be any variable of that name, so the call has to reach the element through it.
	if reference := elementReference(element, context.Document); reference != "" {
		quoted := regexp.QuoteMeta(reference)
		names = append(names, quoted)
		targets = append(targets, `(?:this\.)?\$refs\.`+quoted+`!?`, `(?:this\.)?`+quoted+`[?!]?\.(?:current|value|nativeElement)!?`)
	}
	if id, _ := template.StaticAttributeText(element, "id"); id != "" {
		quoted := regexp.QuoteMeta(id)
		names = append(names, quoted)
		targets = append(targets, `document\.(?:getElementById\(\s*['"]|querySelector\(\s*['"]#)`+quoted+`['"]\s*\)!?`)
	}
	if len(targets) == 0 {
		return false
	}
	call := regexp.MustCompile(`\bCodeMirror\.fromTextArea\(\s*(?:` + strings.Join(targets, "|") + `)\s*(?:as\s+[\w.]+\s*)?[,)]`)
	named := regexp.MustCompile(`(?:^|[^\w$])(?:` + strings.Join(names, "|") + `)(?:[^\w$]|$)`)
	// Text of the page, such as sample code in the textarea itself, must not be read as code before the call.
	scripts := scriptOpening.Split(strings.Join(sources, "<script>"), -1)
	return slices.ContainsFunc(scripts, func(source string) bool {
		if !strings.Contains(source, "CodeMirror.fromTextArea(") {
			return false
		}
		source = withoutComments(source)
		return slices.ContainsFunc(call.FindAllStringIndex(source, -1), func(found []int) bool {
			return !mayBeSkipped(source[:found[0]], named)
		})
	})
}

var choosesInStatement = regexp.MustCompile(`\bif\s*\(|\belse\b|&&|\|\||\?`)
var guardedExit = regexp.MustCompile(`\bif\s*\(([^\n]*)\)\s*\{?\s*(?:return|throw)\b`)
var branchHeader = regexp.MustCompile(`(?:\b(?:if|while|switch)\s*\(([^\n]*)\)|\b(?:else|case\b[^\n]*:|catch\s*(?:\([^()]*\))?))\s*$`)
var clickHeader = regexp.MustCompile(`(?i)\b(?:on:?|@)?click\b[^\n]*$`)
var negatedName = regexp.MustCompile(`^\s*!\s*([\w$.]+)\s*$`)

// mayBeSkipped reads the code before a call: a condition, an early exit or a click decides whether it runs. A check
// that the element exists, or that the editor was not built before, does not count.
func mayBeSkipped(before string, element *regexp.Regexp) bool {
	start := strings.LastIndexAny(before, "\n;{}") + 1
	statement := before[start:]
	if choosesInStatement.MatchString(statement) || start > 0 && before[start-1] == '\n' && continuesOnNextLine(strings.TrimSpace(before[:start])) {
		return true
	}
	harmless := func(condition string) bool {
		editor := negatedName.FindStringSubmatch(condition)
		return !strings.Contains(condition, "&&") && !strings.Contains(condition, "||") && element.MatchString(condition) ||
			editor != nil && strings.Contains(statement, editor[1])
	}
	depth, end := 0, len(before)
	for index := len(before) - 1; index >= 0; index-- {
		switch before[index] {
		case '}':
			depth++
		case '{':
			depth--
		}
		if depth >= 0 {
			continue
		}
		depth = 0
		for _, exit := range guardedExit.FindAllStringSubmatch(before[index+1:end], -1) {
			if !harmless(exit[1]) {
				return true
			}
		}
		end = index
		header := before[strings.LastIndexByte(before[:index], '\n')+1 : index]
		if branch := branchHeader.FindStringSubmatch(header); branch != nil && !harmless(branch[1]) || clickHeader.MatchString(header) {
			return true
		}
	}
	return false
}
