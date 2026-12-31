package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	// How far above a file the folder that states its origin can be.
	maxPackageDepth = 4
	// Short names such as src or lib name too many folders to tell which one was copied.
	minSourceName = 4
)

var (
	// The first words of a folder's own description, which say that the folder is a copy and of what.
	vendoredDescription = regexp.MustCompile("(?i)^(?:this\\s+(?:(?:folder|directory|package|module)\\s+)?(?:is|holds|contains)\\s+)?(?:an?\\s+)?" +
		"vendored\\b[^.\\n]{0,120}?\\b(?:copy\\s+of|from)\\s+(?:the\\s+)?[`'\"]?([\\w./-]*\\w)")
	moduleDocstring = regexp.MustCompile(`\A(?:[ \t]*(?:#[^\n]*)?\r?\n)*[ \t]*(?:"""|''')\s*([\s\S]*?)(?:"""|''')`)
)

// inVendoredCopy tells whether the folder of place says that it is a copy of the folder that holds another site of the
// group. The two are then one implementation and its copy. Teams add modules of their own to such a folder, so the file has
// to be named as one of the source.
func (copies *Judge) inVendoredCopy(place site, sites []site) bool {
	folder := path.Dir(place.file)
	for depth := 0; folder != "." && depth < maxPackageDepth; depth++ {
		if source := copies.vendoredSource(folder); source != "" {
			return slices.ContainsFunc(sites, func(other site) bool {
				return path.Base(other.file) == path.Base(place.file) && !strings.HasPrefix(other.file, folder+"/") && strings.Contains("/"+path.Dir(other.file)+"/", "/"+source+"/")
			})
		}
		folder = path.Dir(folder)
	}
	return false
}

// vendoredSource returns the name of the folder that folder says it was copied from, or "".
func (copies *Judge) vendoredSource(folder string) string {
	source, checked := copies.vendoredSources[folder]
	if checked {
		return source
	}
	for _, description := range []string{packageDocstring(copies.text(folder + "/__init__.py")), firstParagraph(copies.text(folder + "/README.md"))} {
		if match := vendoredDescription.FindStringSubmatch(description); match != nil {
			if name := path.Base(match[1]); len(name) >= minSourceName && name != path.Base(folder) {
				source = name
				break
			}
		}
	}
	copies.vendoredSources[folder] = source
	return source
}

func packageDocstring(text string) string {
	if match := moduleDocstring.FindStringSubmatch(text); match != nil {
		return match[1]
	}
	return ""
}

// firstParagraph returns the first line of a readme that is not a heading or a badge.
func firstParagraph(text string) string {
	for line := range strings.Lines(firstBytes(text, originBytes)) {
		line = strings.TrimLeft(strings.TrimSpace(line), "> *_")
		if line != "" && !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "[") && !strings.HasPrefix(line, "!") {
			return line
		}
	}
	return ""
}
