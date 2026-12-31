package template

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var displayingClass = regexp.MustCompile(`(?::|^d-(?:\w+-)?)!?(?:block|flex|inline|inline-block|inline-flex|grid|inline-grid|flow-root|list-item|inline-table|table(?:-row|-cell|-column|-caption|-(?:row|column|header|footer)-group)?|contents)$`)

// The prefix UnoCSS or Tailwind is configured to put on utility classes, ahead of or behind a variant.
var utilityPrefix = regexp.MustCompile(`(^|:)(?:uno|tw)-`)

// A class written as one literal, such as `{"hidden"}` or `{cn('hidden')}`.
var literalClass = regexp.MustCompile("^\\s*(?:(?:cn|clsx|classnames|classNames|twMerge)\\(\\s*)?(?:'([^']*)'|\"([^\"]*)\"|`([^`$]*)`)\\s*\\)?\\s*$")
var moduleClass = regexp.MustCompile(`^\s*([A-Za-z_$][\w$]*)\.([A-Za-z_][\w]*)\s*$`)
var scriptRemovesHidden = regexp.MustCompile(`classList\.(?:remove|toggle)\(\s*['"](?:hidden|d-none)['"]`)

type moduleClassKey struct{ binding, class string }

type moduleImportsKey struct{}

var moduleImport = regexp.MustCompile(`(?m)^\s*import\s+([A-Za-z_$][\w$]*)\s+from\s+['"](\.{1,2}/[^'"]*\.module\.s?css)['"]`)
var moduleComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

type scriptRemovesHiddenKey struct{}

// IsNotDisplayed reports whether a class takes the element off the page for good: a utility class with nothing that
// shows it again at some breakpoint or state, or a CSS-module class whose only rule is `display: none`. Such an element
// is not in the accessibility tree. fileSystem may be nil, which leaves CSS modules unread.
func IsNotDisplayed(element *MarkupElement, document *MarkupDocument, fileSystem vfs.FS) bool {
	var class *MarkupAttribute
	for _, attribute := range element.Attributes {
		// A second class binding can add a class that shows the element.
		if strings.HasPrefix(attribute.Name, "class:") || (attribute.Name == "class" && class != nil) {
			return false
		}
		if attribute.Name == "class" {
			class = attribute
		}
	}
	if class == nil {
		return false
	}
	classes := class.Value.Text
	if class.Value.Kind == MarkupValueDynamic {
		written := WrittenValue(document, class)
		if reference := moduleClass.FindStringSubmatch(written); reference != nil {
			binding, name := reference[1], reference[2]
			return document.Memo(moduleClassKey{binding, name}, func() any {
				return moduleHidesClass(document, fileSystem, binding, name)
			}).(bool)
		}
		literal := literalClass.FindStringSubmatch(written)
		if literal == nil {
			return false
		}
		classes = literal[1] + literal[2] + literal[3]
	}
	return HasHidingClass(classes) && !document.Memo(scriptRemovesHiddenKey{}, func() any {
		return scriptRemovesHidden.MatchString(document.Text)
	}).(bool)
}

// HasHidingClass reads a class list for a utility that hides at every breakpoint and state.
func HasHidingClass(classes string) bool {
	names := strings.Fields(classes)
	for index, name := range names {
		names[index] = utilityPrefix.ReplaceAllString(name, "$1")
	}
	return !slices.ContainsFunc(names, displayingClass.MatchString) &&
		(slices.Contains(names, "hidden") || slices.Contains(names, "d-none"))
}

// moduleHidesClass reads the stylesheet the document imports under the name. It accepts only a class mentioned once, in
// a top-level rule of its own that sets `display: none`, so no other rule can show it.
func moduleHidesClass(document *MarkupDocument, fileSystem vfs.FS, binding string, class string) bool {
	if fileSystem == nil || document.SourcePath == "" {
		return false
	}
	imports := document.Memo(moduleImportsKey{}, func() any {
		paths := make(map[string]string)
		for _, match := range moduleImport.FindAllStringSubmatch(document.Text, -1) {
			paths[match[1]] = match[2]
		}
		return paths
	}).(map[string]string)
	if imports[binding] == "" {
		return false
	}
	directory := tspath.GetDirectoryPath(document.SourcePath)
	styles, ok := fileSystem.ReadFile(tspath.NormalizePath(tspath.CombinePaths(directory, imports[binding])))
	if !ok {
		return false
	}
	selector := "." + class
	start := uniqueSelector(styles, selector)
	if start < 0 {
		return false
	}
	before := strings.TrimRight(styles[:start], " \t\r\n\f")
	if before != "" && !strings.HasSuffix(before, "}") && !strings.HasSuffix(before, ";") && !strings.HasSuffix(before, "*/") {
		return false
	}
	body, ok := strings.CutPrefix(strings.TrimLeft(styles[start+len(selector):], " \t\r\n\f"), "{")
	if !ok || strings.Count(before, "{") != strings.Count(before, "}") {
		return false
	}
	declarations, _, closed := strings.Cut(body, "}")
	return closed && hiddenByDeclarations(moduleComment.ReplaceAllString(declarations, " "), false, HiddenStyleDescendants)
}

func uniqueSelector(styles, selector string) int {
	found := -1
	for cursor := 0; ; {
		offset := strings.Index(styles[cursor:], selector)
		if offset < 0 {
			return found
		}
		start := cursor + offset
		cursor = start + len(selector)
		if next := charAt(styles, cursor); isWordCharacter(next) || next == '-' {
			continue
		}
		if found >= 0 {
			return -1
		}
		found = start
	}
}
