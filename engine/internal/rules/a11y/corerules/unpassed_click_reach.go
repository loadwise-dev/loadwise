package corerules

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// A component is also reached under names that its tags do not show: through an object of all exports of a folder, a
// second export of an importing file, or an address that only the build configuration explains.

// mayBeInFolder: the address ends with the name of a folder the component is in, such as `components` under a base URL
// or the alias `@icons`, so it need not be a library.
func (callers *clickCallers) mayBeInFolder(address string) bool {
	last := strings.TrimLeft(path.Base(address), "@~#$")
	if strings.Trim(address, "./") == "" {
		return true
	}
	inPackage := strings.TrimPrefix(path.Dir(callers.file), callers.directory)
	return slices.Contains(strings.Split(inPackage, "/"), last)
}

const allExports = "* as "

var allExportsImport = regexp.MustCompile(`^\* as ([\w$]+)\s+from\s*['"]([^'"\n]+)['"]`)

// lookedUpByName: a source takes all exports of the component's file or of a folder around it as one object, and does
// more with that object than read a written name: `Icons[name]`.
func (callers *clickCallers) lookedUpByName(source packageSource) bool {
	for rest := source.text; ; {
		start := strings.Index(rest, allExports)
		if start < 0 {
			return false
		}
		rest = rest[start:]
		imported := allExportsImport.FindStringSubmatch(rest)
		rest = rest[len(allExports):]
		if imported != nil && (callers.leadHere(imported[2], source.path) || callers.mayBeInFolder(imported[2])) && usedWhole(rest, imported[1]) {
			return true
		}
	}
}

// usedWhole: the name stands somewhere behind its import without a member after it.
func usedWhole(source, name string) bool {
	_, rest, _ := strings.Cut(source, name)
	mentions := regexp.MustCompile(`(?:^|[^\w$.])`+regexp.QuoteMeta(name)+`(?:$|[^\w$])`).FindAllString(rest, -1)
	return slices.ContainsFunc(mentions, func(mention string) bool { return !strings.HasSuffix(mention, ".") && !strings.HasSuffix(mention, "?") })
}

// Without a word boundary in front the search for it is a plain text search.
var exportList = regexp.MustCompile(`export\s*\{([^{}]*)\}(\s*from\b)?`)

// listsExport: the source exports a name of its own in `export { Name }`.
func listsExport(source, name string) bool {
	return slices.ContainsFunc(exportList.FindAllStringSubmatch(source, -1), func(list []string) bool {
		return list[2] == "" && slices.ContainsFunc(strings.Split(list[1], ","), func(exported string) bool { return strings.TrimSpace(exported) == name })
	})
}

// exportsAgain: a file that imports the component exports it in a way that its importers are not searched for.
func (callers *clickCallers) exportsAgain(mentions componentMentions, name string, source packageSource) bool {
	return mentions.exportedDefault.MatchString(source.text) || (name != callers.Component || !callers.Named) && listsExport(source.text, name)
}

// A tag behind another tag or a braced expression is part of some markup, even when the start of that is out of reach.
var followsMarkup = regexp.MustCompile(`(?:[^=]>|\})\s*$`)

// mayBeCloned: the project component around the tag copies elements with props added, or the tag stands alone, so its
// element may be kept in a variable, in a file that copies elements.
func (callers *clickCallers) mayBeCloned(source string, start int) bool {
	parent := tagName(enclosingTag(source[max(0, start-parentReach):start]))
	if parent == "" {
		return !followsMarkup.MatchString(source[max(0, start-parentReach):start]) && strings.Contains(source, clonesElement)
	}
	if parent[0] < 'A' || parent[0] > 'Z' {
		return false
	}
	declared := regexp.MustCompile(`\b(?:function|const|let|class)\s+` + regexp.QuoteMeta(parent[strings.LastIndexByte(parent, '.')+1:]) + `\b`)
	return slices.ContainsFunc(callers.files.cloning(), func(other packageSource) bool { return declared.MatchString(other.text) })
}
