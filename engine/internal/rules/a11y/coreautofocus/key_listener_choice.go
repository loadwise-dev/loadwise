package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A search or suggestion list is often driven from its field: the arrow keys move a highlight along the rows and Enter
// runs what a click on the highlighted row runs.

// listChoice is the call a key makes for one entry of a list: `open(results[active].id)`.
type listChoice struct {
	function, list, property string
	// Which of the file's components declares the listener, 0 for a Vue file, which holds only one.
	component int
}

var componentStart = regexp.MustCompile(`(?m)^(?:export\s+)?(?:default\s+)?(?:(?:(?:async\s+)?function|class)\s+[A-Z]|` +
	`const\s+[A-Z]\w*[a-z]\w*\s*(?::[^=\n]*)?=\s*(?:React\.)?(?:\(|function\b|memo\b|forwardRef\b|observer\b))`)

type componentStartsKey struct{}

// componentAt searches starts found once, so that thousands of rows do not each read the file again.
func componentAt(document *template.MarkupDocument, offset int) int {
	if strings.HasSuffix(document.File, ".vue") {
		return 0
	}
	starts := document.Memo(componentStartsKey{}, func() any {
		var offsets []int
		for _, found := range componentStart.FindAllStringIndex(document.Text, -1) {
			offsets = append(offsets, found[0])
		}
		return offsets
	}).([]int)
	index, _ := slices.BinarySearch(starts, offset)
	return index
}

type listChoicesKey struct{}

// The name of the function that a key listener or a keydown attribute runs.
var keyListenerName = regexp.MustCompile(`(?:addEventListener\(\s*["']keydown["']\s*,|onKeyDown(?:Capture)?=\{|onkeydown=\{|@keydown(?:\.(?:prevent|stop|capture|passive|native))*=")` +
	`\s*(?:(?:\([^()]*\)|[\w$]+)\s*=>\s*)?(?:\{\s*)?(?:this\.)?([\w$]+)`)

var htmlComment = regexp.MustCompile(`<!--[\s\S]*?-->`)

var enterKey = regexp.MustCompile(`['"]Enter['"]`)

// Where the code for Enter has ended at the latest.
var anotherKey = regexp.MustCompile(`['"](?:ArrowUp|ArrowDown|Escape)['"]|(?:\b(?:key|code)\s*[!=]==?|\bcase)\s*['"]`)
var requiredModifier = regexp.MustCompile(`(?:^|[^!\w$.])[\w$]+\??\.(?:meta|ctrl|alt|shift)Key`)

var entryCall = regexp.MustCompile(`([\w$]+)\(\s*([\w$]+(?:\??\.[\w$]+)*)(\[\s*[A-Za-z_$][\w$.]*\s*\]!?)?((?:\??\.[\w$]+)*)\s*(?:,\s*(?:e|ev|evt|event|\$event)\s*)?\)`)
var namedEntry = regexp.MustCompile(`\b(?:const|let)\s+([\w$]+)\s*=\s*([\w$]+(?:\??\.[\w$]+)*)\[\s*[A-Za-z_$][\w$.]*\s*\]`)

var entryClick = regexp.MustCompile(`^(?:(?:\([^()]*\)|[\w$]+)\s*=>\s*)?\{?\s*(?:this\.)?([\w$]+)\(\s*([\w$]+)((?:\??\.[\w$]+)*)` +
	`\s*(?:,\s*(?:e|ev|evt|event|\$event)\s*)?\)\s*;?\s*\}?$`)

// The `v-for` of the start tag the text begins with.
var loopDirective = regexp.MustCompile(`^<[\w.-]+(?:\s+[^\s=>/]+(?:\s*=\s*(?:"[^"]*"|'[^']*'))?)*?\s+v-for\s*=\s*"([^"]*)"`)

// The longest stretch of code read after Enter, and before a row for the loop that renders it.
const (
	enterReach = 300
	loopReach  = 3000
)

// listName drops the parts that only say where the list is kept, so the template and the script name it alike.
func listName(expression string) string {
	expression = strings.ReplaceAll(expression, "?.", ".")
	expression = strings.TrimPrefix(strings.TrimPrefix(expression, "this."), "state.")
	return strings.TrimSuffix(expression, ".value")
}

// enterChoices reads the document's key listeners once, however many rows ask.
func enterChoices(context *RuleContext) []listChoice {
	document := context.Document
	return document.Memo(listChoicesKey{}, func() any {
		var choices []listChoice
		if !strings.Contains(document.Text, "ArrowDown") {
			return choices
		}
		read := map[string]bool{}
		written := htmlComment.ReplaceAllString(comment.ReplaceAllString(document.Text, ""), "")
		for _, listener := range keyListenerName.FindAllStringSubmatch(written, -1) {
			if name := listener[1]; !read[name] {
				read[name] = true
				body := onlyBody(context, name)
				component := componentAt(document, strings.Index(document.Text, body))
				for _, choice := range choicesOnEnter(comment.ReplaceAllString(body, "")) {
					choice.component = component
					choices = append(choices, choice)
				}
			}
		}
		return choices
	}).([]listChoice)
}

// choicesOnEnter: the calls a handler that also answers the arrow keys makes on a plain Enter.
func choicesOnEnter(body string) []listChoice {
	if !strings.Contains(body, "ArrowDown") {
		return nil
	}
	entries := map[string]string{}
	for _, entry := range namedEntry.FindAllStringSubmatch(body, -1) {
		entries[entry[1]] = entry[2]
	}
	var choices []listChoice
	for _, enter := range enterKey.FindAllStringIndex(body, -1) {
		// `event.metaKey && event.key === 'Enter'` asks for the modifier before it names the key.
		if requiredModifier.MatchString(body[strings.LastIndexAny(body[:enter[0]], ";{}")+1 : enter[0]]) {
			continue
		}
		after := body[enter[1]:min(len(body), enter[1]+enterReach)]
		if end := anotherKey.FindStringIndex(after); end != nil {
			after = after[:end[0]]
		}
		for _, call := range entryCall.FindAllStringSubmatchIndex(after, -1) {
			if requiredModifier.MatchString(after[:call[0]]) {
				break
			}
			list, property := after[call[4]:call[5]], after[call[8]:call[9]]
			if call[6] < 0 {
				list, property = heldEntry(list, entries)
			}
			if list != "" {
				choices = append(choices, listChoice{function: after[call[2]:call[3]], list: listName(list), property: property})
			}
		}
	}
	return choices
}

// heldEntry is the list and property `chosen.id` names through the local that holds the entry; `results[i].id` names the
// list itself.
func heldEntry(value string, entries map[string]string) (list, property string) {
	local, rest, dotted := strings.Cut(value, ".")
	if dotted {
		property = "." + rest
	}
	return entries[strings.TrimSuffix(local, "?")], property
}

// choosesByEnter reports a row whose click the arrow keys and Enter make too: the key listener calls the same function
// with the same list's entry, and the row marks itself by its position in that list.
func choosesByEnter(element *template.MarkupElement, context *RuleContext) bool {
	click := template.AttributeNamed(element, "onclick")
	if click == nil {
		return false
	}
	call := entryClick.FindStringSubmatch(strings.TrimSpace(handlerSource(context.Document, click)))
	if call == nil {
		return false
	}
	function, item, property := call[1], call[2], call[3]
	choices := enterChoices(context)
	if !slices.ContainsFunc(choices, func(choice listChoice) bool { return choice.function == function }) {
		return false
	}
	list, position := loopOver(item, click, element, context)
	row := len(context.Document.Text) - len(template.TextFrom(context.Document, element.Line, element.Column))
	return list != "" && slices.Contains(choices, listChoice{function, listName(list), property, componentAt(context.Document, row)}) &&
		marksPosition(element, position, context.Document)
}

// loopOver is the list that renders item and the name of its position in it, from `v-for` or the nearest `.map`.
func loopOver(item string, click *template.MarkupAttribute, element *template.MarkupElement, context *RuleContext) (list, position string) {
	name := regexp.QuoteMeta(item)
	var vueLoop *regexp.Regexp
	ancestors := context.Ancestors
	for level := len(ancestors); level >= 0; level-- {
		owner := element
		if level < len(ancestors) {
			owner = ancestors[level]
		}
		tag := template.TextFrom(context.Document, owner.Line, owner.Column)
		if loop := loopDirective.FindStringSubmatch(tag); loop != nil {
			if vueLoop == nil {
				vueLoop = regexp.MustCompile(`^\s*\(?\s*` + name + `\s*,\s*([\w$]+)[^)]*?\)?\s+(?:in|of)\s+([\w$.?]+)\s*$`)
			}
			if parts := vueLoop.FindStringSubmatch(loop[1]); parts != nil {
				return parts[2], parts[1]
			}
		}
	}
	text := context.Document.Text
	start := len(text) - len(template.TextFrom(context.Document, click.Line, click.Column))
	before := text[max(0, start-loopReach):start]
	// Only the nearest `.map` renders the row. One the pattern cannot read, such as `recent.filter(Boolean).map`, leaves
	// the list unknown.
	nearest := strings.LastIndex(before, "map(")
	if nearest < 0 {
		return "", ""
	}
	before = before[strings.LastIndexFunc(before[:nearest], endsListName)+1:]
	mapped := regexp.MustCompile(`([\w$]+(?:\??\.[\w$]+)*)\??\.map\(\s*\(\s*` + name + `\s*(?::[^,()]*)?,\s*([\w$]+)`)
	found := mapped.FindStringSubmatch(before)
	if found == nil {
		return "", ""
	}
	return found[1], found[2]
}

// endsListName is false for the characters a list such as `props.results?.items` is written with.
func endsListName(character rune) bool {
	return character != '$' && character != '_' && character != '.' && character != '?' &&
		(character < '0' || character > '9') && (character < 'a' || character > 'z') && (character < 'A' || character > 'Z')
}

// marksPosition: the row compares its position with something, itself or in a function it hands the position to.
func marksPosition(element *template.MarkupElement, position string, document *template.MarkupDocument) bool {
	name := regexp.QuoteMeta(position)
	marked := regexp.MustCompile(`(?:^|[^\w$.])` + name + `\s*[!=]==?|[!=]==?\s*` + name + `(?:$|[^\w$.(\[])|\w\(\s*` + name + `\s*\)`)
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return marked.MatchString(template.WrittenValue(document, attribute))
	})
}
