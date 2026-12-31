package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const actionLabelReason = "A Svelte action on this control sets its accessible name when it mounts. Check the text it receives."

var obsidianTooltipImport = regexp.MustCompile(`import\s*\{[^}]*\bsetTooltip\b[^}]*\}\s*from\s*['"]obsidian['"]`)
var objectArgument = regexp.MustCompile(`^[{\s]*['"]?[\w-]+['"]?\s*:`)
var labelKey = regexp.MustCompile(`(?:\b(?:label|ariaLabel)\b|['"]aria-label['"])\s*(:\s*(?:['"\x60]\s*['"\x60]|undefined\b|null\b))?[:,}\s]`)
var blankArgument = regexp.MustCompile(`^[{\s]*(?:['"\x60]\s*['"\x60]|undefined|null|true|false)?[\s}]*$`)

func explainActionLabel(result *rule.Finding, element *template.MarkupElement, context *RuleContext) {
	if result.String("contextualReason") != "" || result.RuleID() != "a11y-missing-form-label" {
		return
	}
	for _, attribute := range element.Attributes {
		name, isAction := strings.CutPrefix(attribute.Name, "use:")
		if isAction && mayCarryLabel(template.WrittenValue(context.Document, attribute)) && actionNames(context, name) {
			result.Set("contextualReason", actionLabelReason)
			return
		}
	}
}

// An object written in place must have a label among its keys; any other argument may hold one.
func mayCarryLabel(argument string) bool {
	if blankArgument.MatchString(argument) {
		return false
	}
	if !objectArgument.MatchString(argument) {
		return true
	}
	label := labelKey.FindStringSubmatch(argument)
	return label != nil && label[1] == ""
}

// actionNames reads the module the document imports the action from.
func actionNames(context *RuleContext, action string) bool {
	document, fileSystem := context.Document, context.FileSystem
	if fileSystem == nil || !isAbsolutePath(document.File) {
		return false
	}
	imported := regexp.MustCompile(`import\s+(?:` + regexp.QuoteMeta(action) + `\s*(?:,\s*\{[^}]*\})?|\{[^}]*\b` +
		regexp.QuoteMeta(action) + `\b[^}]*\})\s*from\s*['"]([^'"\n]+)['"]`).FindStringSubmatch(document.Text)
	if imported == nil {
		return false
	}
	file := tspath.NormalizePath(document.File)
	directory := nearestPackage(fileSystem, file)
	name := imported[1]
	if rest, library := strings.CutPrefix(name, "$lib/"); library {
		name = "src/lib/" + rest
	}
	module := resolveModule(fileSystem, file, directory, name)
	if module == "" {
		return false
	}
	source, err := system.ReadBoundedSource(fileSystem, module, "Action module")
	if err != nil {
		return false
	}
	node, body := functionParts(withoutComments(source), action)
	if node == "" {
		return false
	}
	// An action can also label a tip of its own; only a write to the element it is given names the control.
	writesName := regexp.MustCompile(`(?:^|[^\w$.])` + regexp.QuoteMeta(node) +
		`(?:\.setAttribute\(\s*['"\x60]aria-label(?:ledby)?['"\x60]\s*,\s*[^\s'"\x60]|\.ariaLabel\s*=\s*[^=\s'"\x60])`)
	hostNames := regexp.MustCompile(`\bsetTooltip\(\s*` + regexp.QuoteMeta(node) + `\s*,\s*[^\s'"\x60]`)
	return writesName.MatchString(body) || obsidianTooltipImport.MatchString(source) && hostNames.MatchString(body)
}

var firstParameter = regexp.MustCompile(`^\s*(?:async\s*)?(?:<[^>]*>\s*)?\(?\s*([\w$]+)`)

// functionParts are the first parameter and the braces of the named function, "" when the module does not declare it here.
func functionParts(source, name string) (parameter, body string) {
	declared := regexp.MustCompile(`(?:function\s+` + regexp.QuoteMeta(name) + `\s*(?:<[^>]*>)?\(|(?:const|let)\s+` +
		regexp.QuoteMeta(name) + `\b[^=\n]*=)`).FindStringIndex(source)
	if declared == nil {
		return "", ""
	}
	first := firstParameter.FindStringSubmatch(source[declared[1]:])
	if first == nil {
		return "", ""
	}
	return first[1], bracesAfter(source, declared[1])
}

func bracesAfter(source string, from int) string {
	start := strings.IndexByte(source[from:], ')')
	if start < 0 {
		return ""
	}
	start += from
	open := strings.IndexByte(source[start:], '{')
	if open < 0 {
		return ""
	}
	depth := 0
	for index := start + open; index < len(source); index++ {
		switch source[index] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return source[start+open : index+1]
			}
		}
	}
	return ""
}
