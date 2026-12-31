package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var importantlyHidden = regexp.MustCompile(`(?i)display\s*:\s*none\s*!\s*important`)

// What shows an element that a `[hidden]` style with priority hides, after the code that names the element.
var hiddenLifted = regexp.MustCompile(`\??\.hidden\s*=[^=]|\??\.(?:remove|toggle)Attribute\(\s*['"\x60]hidden|\.(?:removeAttr|attr|prop)\(\s*['"\x60]hidden|\[\s*['"\x60]hidden['"\x60]\s*\]\s*=[^=]`)
var liftedLookup = regexp.MustCompile(`(?:getElementById|querySelector|querySelectorAll|\$)\(\s*(?:'([^'\n]+)'|"([^"\n]+)")\s*\)$`)
var liftedName = regexp.MustCompile(`([\w$]+)$`)
var lookedUp = regexp.MustCompile(`^(?:document\.)?(getElementById|querySelector|\$)\(\s*(?:'([^'\n]+)'|"([^"\n]+)")\s*\)\s*(?:[;,\n]|$)`)
var selectorName = regexp.MustCompile(`([#.])([\w-]+)`)

const liftReach = 200

// keptByHiddenAttribute is for pages whose styles could otherwise override `hidden`: a `[hidden]` rule with priority settles it.
func keptByHiddenAttribute(chain []*template.MarkupElement, context *RuleContext) bool {
	hidden := slices.DeleteFunc(slices.Clone(chain), func(element *template.MarkupElement) bool {
		value, written := template.StaticAttributeText(element, "hidden")
		return !written || value == "until-found" || template.HasAttribute(element, "style")
	})
	if len(hidden) == 0 || !plainHtmlFile.Test(context.Document.File) || !forcesHiddenAttribute(context) {
		return false
	}
	lifted, known := liftedSelectors(context)
	return known && slices.ContainsFunc(hidden, func(element *template.MarkupElement) bool {
		return onlyReadScriptsReach(element, context) && !slices.ContainsFunc(lifted, func(selector string) bool { return maySelect(selector, element) })
	})
}

func forcesHiddenAttribute(context *RuleContext) bool {
	return slices.ContainsFunc(pageStyles(context), func(rule styleRule) bool {
		return !rule.conditional && importantlyHidden.MatchString(rule.body) &&
			slices.ContainsFunc(rule.selectors, func(selector string) bool { return strings.TrimSpace(selector) == "[hidden]" })
	})
}

type liftedSelectorsKey struct{}

type liftedElements struct {
	selectors []string
	known     bool
}

// liftedSelectors names every element whose `hidden` attribute a script of the page writes. known is false when a write
// goes to an element that the script does not look up by a written selector.
func liftedSelectors(context *RuleContext) (selectors []string, known bool) {
	lifted := context.Document.Memo(liftedSelectorsKey{}, func() any {
		scripts, complete := everyPageScript(context)
		if !complete {
			return liftedElements{}
		}
		// The scripts of one page share their global names.
		source := withoutComments(strings.Join(append([]string{context.Document.Text}, scripts...), "\n"))
		elements := liftedElements{known: true}
		for _, write := range hiddenLifted.FindAllStringIndex(source, -1) {
			receivers := liftReceivers(source, write[0])
			if len(receivers) == 0 {
				return liftedElements{}
			}
			elements.selectors = append(elements.selectors, receivers...)
		}
		return elements
	}).(liftedElements)
	return lifted.selectors, lifted.known
}

// liftReceivers are the selectors behind `lookup("...").hidden =` or `name.hidden =`, none when one stays unknown.
func liftReceivers(source string, end int) []string {
	before := source[max(0, end-liftReach):end]
	if lookup := liftedLookup.FindStringSubmatch(before); lookup != nil {
		return []string{writtenSelector(strings.HasPrefix(lookup[0], "getElementById"), lookup[1]+lookup[2])}
	}
	name := liftedName.FindString(before)
	if name == "" {
		return nil
	}
	quoted := regexp.QuoteMeta(name)
	// The same name as a parameter stands for another element. A condition on the name reads the same and is left out too.
	parameter := regexp.MustCompile(`\((?:[^()\n]*[^\w$])?` + quoted + `(?:[^\w$][^()\n]*)?\)\s*\{|(?:^|[^\w$.])` + quoted + `(?:\s*,[^()\n]*)?\s*\)?\s*=>`)
	if parameter.MatchString(source) {
		return nil
	}
	var selectors []string
	for _, assigned := range regexp.MustCompile(`(?:^|[^\w$])`+quoted+`\s*(?:=|:)\s*`).FindAllStringIndex(source, -1) {
		if strings.HasPrefix(source[assigned[1]:], "=") {
			continue
		}
		lookup := lookedUp.FindStringSubmatch(source[assigned[1]:min(len(source), assigned[1]+liftReach)])
		if lookup == nil {
			return nil
		}
		selectors = append(selectors, writtenSelector(lookup[1] == "getElementById", lookup[2]+lookup[3]))
	}
	return selectors
}

func writtenSelector(isID bool, text string) string {
	if isID {
		return "#" + text
	}
	return text
}

// maySelect is false only when the last part of the selector asks for an id, class or tag the element does not have.
func maySelect(selector string, element *template.MarkupElement) bool {
	if strings.ContainsAny(selector, ",:") {
		return true
	}
	parts := strings.Fields(strings.NewReplacer(">", " ", "+", " ", "~", " ").Replace(selector))
	if len(parts) == 0 {
		return true
	}
	last, _, _ := strings.Cut(parts[len(parts)-1], "[")
	id, _ := template.StaticAttributeText(element, "id")
	class, _ := template.StaticAttributeText(element, "class")
	for _, name := range selectorName.FindAllStringSubmatch(last, -1) {
		if name[1] == "#" && name[2] != id || name[1] == "." && !slices.Contains(strings.Fields(class), name[2]) {
			return false
		}
	}
	tag := last[:len(last)-len(strings.TrimLeft(last, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-"))]
	return tag == "" || strings.EqualFold(tag, element.TagName)
}
