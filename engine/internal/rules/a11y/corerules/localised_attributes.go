package corerules

import (
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// An attribute whose name says it holds a message key: `i18n-aria-label`, `data-message-id`, `data-l10n-text`.
var messageKeyAttribute = regexp.MustCompile(`(?i)(?:^|[-_:])(?:i18n|l10n|locali[sz]\w*|translat\w*|msg|message)(?:[-_:]|$)`)

// Keys for these targets fill something other than the element's name.
var otherMessageTarget = regexp.MustCompile(`(?i)[-_:](?:placeholder|title|tooltip|alt|value|src|href)$`)

// A selector of every element that carries an attribute: `querySelectorAll('[data-message-id]')`.
var attributeSelector = regexp.MustCompile(`['"\x60]\[([\w:.-]+)\]['"\x60]`)

// What the script does with each selected element must look up a message and write it as text or as aria-label.
var messageLookup = regexp.MustCompile(`(?i)i18n|l10n|getMessage|translat|locali[sz]|\bt\(`)

// The element a selector's loop visits: `.forEach((el) =>` or `.forEach(function (el)` after the selector, or
// `for (const el of` just before it. A write to any other element, such as a toast, does not name this one.
var forEachElement = regexp.MustCompile(`^[^;{}]*?\.forEach\(\s*(?:function\s*[\w$]*\s*)?\(?\s*([A-Za-z_$][\w$]*)`)
var forOfElement = regexp.MustCompile(`for\s*\(\s*(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s+of\s+[\w$.]*querySelectorAll\(\s*$`)

// The room before a selector that a `for...of` header takes.
const loopHeadBytes = 120

// The room one selector's loop takes to write the message.
const selectorLoopBytes = 400

var localisedAttributesKey = rule.NewKey[*sync.Map]("a11y.package-localised-attributes")

type localisedAttributesMemo struct{}

// namedByLocalisedAttribute is true when the element holds a message key in an attribute that a script of its package
// selects on every element and writes the message of into its text or aria-label.
func namedByLocalisedAttribute(element *template.MarkupElement, context *RuleContext) bool {
	var candidates []string
	for _, attribute := range element.Attributes {
		if isMessageKeyAttribute(attribute) {
			candidates = append(candidates, attribute.Name)
		}
	}
	if len(candidates) == 0 {
		return false
	}
	written := context.Document.Memo(localisedAttributesMemo{}, func() any {
		return packageLocalisedAttributes(context.FileSystem, context.Document.File)
	}).(map[string]bool)
	for _, name := range candidates {
		if written[name] {
			return true
		}
	}
	return false
}

// The bare `i18n` attribute lists its own targets; namesByI18nKey reads those.
func isMessageKeyAttribute(attribute *template.MarkupAttribute) bool {
	return attribute.Name != "i18n" && attribute.Value.Kind == staticValueKind && strings.TrimSpace(attribute.Value.Text) != "" &&
		messageKeyAttribute.MatchString(attribute.Name) && !otherMessageTarget.MatchString(attribute.Name)
}

// packageLocalisedAttributes reads the package's sources once per scan where programs share what they read. An answer
// reached past a failed listing or read is not shared.
func packageLocalisedAttributes(fileSystem vfs.FS, file string) map[string]bool {
	if fileSystem == nil || !isAbsolutePath(file) {
		return map[string]bool{}
	}
	directory := nearestPackage(fileSystem, file)
	if directory == "" {
		return map[string]bool{}
	}
	carrier, shares := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !shares || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		names, _ := collectLocalisedAttributes(fileSystem, directory)
		return names
	}
	shared := localisedAttributesKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	if known, ok := shared.Load(directory); ok {
		return known.(map[string]bool)
	}
	names, complete := collectLocalisedAttributes(fileSystem, directory)
	if complete {
		shared.Store(directory, names)
	}
	return names
}

func collectLocalisedAttributes(fileSystem vfs.FS, directory string) (map[string]bool, bool) {
	names := map[string]bool{}
	_, complete := searchPackageSources(fileSystem, directory, func(source string) bool {
		addLocalisedAttributes(source, names)
		return false
	})
	return names, complete
}

// addLocalisedAttributes adds each selected message-key attribute whose loop, up to the next selector, writes a message.
func addLocalisedAttributes(source string, names map[string]bool) {
	if !strings.Contains(source, "[") || !messageLookup.MatchString(source) {
		return
	}
	selectors := attributeSelector.FindAllStringSubmatchIndex(source, -1)
	for index, selector := range selectors {
		// HTML attribute names are case-insensitive and the markup model holds them in lower case.
		name := strings.ToLower(source[selector[2]:selector[3]])
		if !messageKeyAttribute.MatchString(name) || otherMessageTarget.MatchString(name) {
			continue
		}
		end := min(selector[1]+selectorLoopBytes, len(source))
		if index+1 < len(selectors) {
			end = min(end, selectors[index+1][0])
		}
		loop := source[selector[1]:end]
		head := source[max(0, selector[0]-loopHeadBytes):selector[0]]
		if messageLookup.MatchString(loop) && writesVisitedName(head, loop) {
			names[name] = true
		}
	}
}

// writesVisitedName is true when the loop writes the text or the aria-label of the element it visits.
func writesVisitedName(head, loop string) bool {
	visited := forEachElement.FindStringSubmatch(loop)
	if visited == nil {
		visited = forOfElement.FindStringSubmatch(head)
	}
	if visited == nil {
		return false
	}
	element := regexp.QuoteMeta(visited[1])
	write := template.DynamicPattern(`(?:^|[^\w$.])` + element + `\.(?:(?:textContent|innerText|innerHTML|ariaLabel)\s*=[^=]|setAttribute\(\s*['"\x60]aria-label['"\x60])`)
	return write.MatchString(loop)
}
