package analysismodule

import (
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const maxHtmlEntryBytes = 1024 * 1024

var (
	rawTextTags            = map[string]bool{"iframe": true, "noembed": true, "noframes": true, "noscript": true, "script": true, "style": true, "textarea": true, "title": true, "xmp": true}
	inertTags              = map[string]bool{"math": true, "svg": true, "template": true}
	foreignSelfClosingTags = map[string]bool{"math": true, "svg": true}
	scriptTypes            = map[string]bool{"": true, "module": true, "text/javascript": true, "application/javascript": true, "text/ecmascript": true, "application/ecmascript": true}
)

// A trailing slash closes the tag only after whitespace, a closing quote or the tag name; in `a=b/` it belongs to the unquoted value.
var selfClosingDelimiter = jsre.MustCompile(`(?:^|[\s"'])\/$`, "")
var localSource = jsre.MustCompile(`^(?!\/\/)[\w./-]+\.[cm]?[jt]sx?$`, "i")
var attributePattern = jsre.MustCompile(`([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>\x60]+)))?`, "g")

// elementPattern is the sticky `element` regular expression: callers accept a match only at the offset they asked for.
var elementPattern = jsre.MustCompile(`<(\/)?([a-z][a-z0-9:-]*)(?=[\s/>])((?:[^"'<>]|"[^"]*"|'[^']*')*)>|<!--(?:[\s\S]*?--!?>|[\s\S]*$)|<!doctype(?:\s[^<>]*)?>`, "i")

// rawTextEndTags are `new RegExp('</' + name + '\\s*>', 'gi')` for each raw text tag.
var rawTextEndTags = map[string]*jsre.Regexp{
	"iframe":   jsre.MustCompile(`</iframe\s*>`, "gi"),
	"noembed":  jsre.MustCompile(`</noembed\s*>`, "gi"),
	"noframes": jsre.MustCompile(`</noframes\s*>`, "gi"),
	"noscript": jsre.MustCompile(`</noscript\s*>`, "gi"),
	"script":   jsre.MustCompile(`</script\s*>`, "gi"),
	"style":    jsre.MustCompile(`</style\s*>`, "gi"),
	"textarea": jsre.MustCompile(`</textarea\s*>`, "gi"),
	"title":    jsre.MustCompile(`</title\s*>`, "gi"),
	"xmp":      jsre.MustCompile(`</xmp\s*>`, "gi"),
}

// parseAttributes: offsets and strings here are bytes of UTF-8 text, which never leave this file.
func parseAttributes(text string) map[string]string {
	attributes := map[string]string{}
	for _, match := range attributePattern.All(text) {
		name, _ := match.Group(1)
		key := jskit.ToLowerCase(name)
		if _, known := attributes[key]; known {
			continue
		}
		value := ""
		for _, group := range []int{2, 3, 4} {
			if captured, matched := match.Group(group); matched {
				value = captured
				break
			}
		}
		attributes[key] = value
	}
	return attributes
}

func xmlSectionEnd(text string, start int) (int, bool) {
	var delimiter string
	if strings.HasPrefix(text[start:], "<?") {
		delimiter = "?>"
	} else if strings.HasPrefix(text[start:], "<![CDATA[") {
		delimiter = "]]>"
	} else {
		return 0, false
	}
	end := strings.Index(text[start+2:], delimiter)
	if end == -1 {
		return len(text), true
	}
	return start + 2 + end + len(delimiter), true
}

// Markup inside raw text such as inline JavaScript or a textarea is not parsed as HTML.
func skipRawText(prepared func() *jsre.Input, text string, name string, offset int) int {
	endTag, isRawText := rawTextEndTags[name]
	if !isRawText || !rawTextTags[name] {
		return offset
	}
	if offset > len(text) {
		return len(text)
	}
	if end, decided := plainRawTextEnd(text, name, offset); decided {
		return end
	}
	input := prepared()
	if match := endTag.ExecInput(input, offset); match != nil {
		return match.End()
	}
	return len(text)
}

func isASCIILetter(character byte) bool {
	return (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

// nextMarkup is `/<(?:\/?[a-z]|[!?])/gi` run from a byte offset: the offset of the next tag-like `<`, or -1.
func nextMarkup(text string, from int) int {
	for index := from; index < len(text); index++ {
		if text[index] != '<' || index+1 >= len(text) {
			continue
		}
		next := text[index+1]
		if isASCIILetter(next) || next == '!' || next == '?' {
			return index
		}
		if next == '/' && index+2 < len(text) && isASCIILetter(text[index+2]) {
			return index
		}
	}
	return -1
}

// htmlPage is what the tags read so far say about a document's scripts.
type htmlPage struct {
	entries []string
	inert   []string
}

// readTag records one tag and returns where the markup resumes; false ends the reading.
func (page *htmlPage) readTag(prepared func() *jsre.Input, text string, tag *pageElement) (int, bool) {
	next, attributes := tag.end, tag.attributes
	if tag.name == "" {
		return next, true
	}
	name := jskit.ToLowerCase(tag.name)
	if tag.closing {
		if len(page.inert) > 0 && page.inert[len(page.inert)-1] == name {
			page.inert = page.inert[:len(page.inert)-1]
		}
		return next, true
	}
	isSelfClosingForeign := foreignSelfClosingTags[name] && selfClosingDelimiter.Test(jskit.TrimEnd(attributes))
	if inertTags[name] && !isSelfClosingForeign {
		page.inert = append(page.inert, name)
	}
	if name == "plaintext" {
		return next, false
	}
	if len(page.inert) == 0 && (name == "base" || name == "script") {
		values := parseAttributes(attributes)
		if _, hasHref := values["href"]; name == "base" && hasHref {
			// A base address moves every relative script, so none of them can be resolved.
			page.entries = []string{}
			return next, false
		}
		src := jskit.Trim(values["src"])
		scriptType := jskit.ToLowerCase(jskit.Trim(values["type"]))
		if name == "script" && src != "" && scriptTypes[scriptType] && localSource.Test(src) {
			page.entries = append(page.entries, src)
		}
	}
	return skipRawText(prepared, text, name, next), true
}

// Finding the script tags of a page is most of the work of the entry points in a project with many pages.
const minimumPagesForWorkers = 16

// pageScripts is the script sources of each page, read in parallel where the host has workers.
func pageScripts(input entryPointInput, pages []string) [][]string {
	scripts := make([][]string, len(pages))
	workers := min(input.workers, len(pages))
	if input.newWorkerFS == nil || workers < 2 || len(pages) < minimumPagesForWorkers {
		for index, page := range pages {
			scripts[index] = scriptsOfPage(input.fileSystem, platformJoin(input.root, page))
		}
		return scripts
	}
	idle := make(chan vfs.FS, workers)
	for range workers {
		idle <- input.newWorkerFS()
	}
	parallel.For(len(pages), workers, func(index int) {
		fileSystem := <-idle
		defer func() { idle <- fileSystem }()
		scripts[index] = scriptsOfPage(fileSystem, platformJoin(input.root, pages[index]))
	})
	return scripts
}

func scriptsOfPage(fileSystem vfs.FS, absolute string) []string {
	system.PreloadRegularFile(fileSystem, absolute, maxHtmlEntryBytes)
	size, _ := fileSizeOf(fileSystem, absolute)
	if size == 0 || size > maxHtmlEntryBytes {
		return nil
	}
	contents := readFile(fileSystem, absolute)
	if contents == nil || !scriptTag.MatchString(*contents) {
		return nil
	}
	return htmlScriptEntries(*contents)
}

// scriptTag passes every page elementPattern can find a script with attributes in: `\s` of JavaScript also matches a
// no-break space or a vertical tab, which `\s` of Go does not.
var scriptTag = regexp.MustCompile(`(?i)<script[^>]`)

// htmlScriptEntries takes the TS default `text = ”`.
func htmlScriptEntries(text string) []string {
	page := htmlPage{entries: []string{}, inert: []string{}}
	// Every tag is matched against the same text, so it is decoded once, and only for a page that needs the engine.
	prepared := sync.OnceValue(func() *jsre.Input { return jsre.NewInput(text) })
	for start := nextMarkup(text, 0); start != -1; start = nextMarkup(text, start+1) {
		next, isSection := xmlSectionEnd(text, start)
		if !isSection {
			tag := elementAt(prepared, text, start)
			if tag == nil {
				return []string{}
			}
			var more bool
			next, more = page.readTag(prepared, text, tag)
			if !more {
				break
			}
		}
		// The markup regular expression resumes at lastIndex, so the next search starts there.
		start = next - 1
	}
	return page.entries
}
