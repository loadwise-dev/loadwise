package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	devtoolsPanelReason     = "The project opens this page only as a browser developer-tools panel, where the viewport tag has no effect."
	framedPlaceholderReason = "This page has no title, text or scripts and the project loads it into a frame, so a script supplies what is read. Set the language where that content is written."
)

var panelAddress = regexp.MustCompile(`\bdevtools\s*\.\s*panels\s*\.\s*create\(\s*[^,()]*,\s*[^,()]*,\s*['"\x60][^'"\x60\n]*$`)
var comparedAddress = regexp.MustCompile(`(?:\.\s*(?:endsWith|startsWith|includes|indexOf)\(\s*|[=!]==?\s*)['"\x60][^'"\x60\n]*$`)

// An extension's address is given to a property, as in a message to the script that creates the frame. Such an address
// names the file, so a folder or module of the same bare name leads nobody to the page.
var sentAddress = regexp.MustCompile(`([a-z]+[A-Z_]\w*)['"]?\s*:\s*[\w$.]*\bgetURL\(\s*['"\x60][^'"\x60\n]*$`)

// A test names a page to check what the project ships, and loads nothing for a user.
var testFileName = regexp.MustCompile(`(?i)\.(?:test|spec)\.[cm]?[jt]sx?$`)

var bodyWithNothing = regexp.MustCompile(`(?i)<body\b[^<>]*>\s*</body>`)

// isFramedPlaceholder: nothing in the page is read unless a script writes it.
func isFramedPlaceholder(document *template.MarkupDocument) bool {
	markup := markupComment.ReplaceAllString(document.Text, " ")
	lower := strings.ToLower(markup)
	return bodyWithNothing.MatchString(markup) && !strings.Contains(lower, "<title") && !strings.Contains(lower, "<script")
}

// mentionsOf are the places outside the page that write its file name.
func (references *projectReferences) mentionsOf(page string) []pageMention {
	var found []pageMention
	for _, mention := range references.mentions[strings.ToLower(tspath.GetBaseFileName(page))] {
		if mention.file != page {
			found = append(found, mention)
		}
	}
	return found
}

// A build that takes the page as its template puts the bundle into it, so the page is where the language belongs.
var buildInput = regexp.MustCompile(`(?i)\b(?:template|input|entry)\w*["']?\s*:[^;\n]*$`)

// loadsIntoFrame: a mention of the page puts it into a frame, and none leads people or a build to it.
func (references *projectReferences) loadsIntoFrame(page string) bool {
	name, tail := strings.ToLower(tspath.GetBaseFileName(page)), pageTail(page)
	framed := false
	for _, mention := range references.mentionsOf(page) {
		names, leading := mention.names(page, name, tail), before(mention, longestCallContext)
		switch {
		case !names && references.pages[mention.target()]:
			// The address of another page of the same name.
		case names && isFrameAddress(mention):
			framed = true
		case leadsPeople.MatchString(leading), buildInput.MatchString(leading):
			return false
		}
	}
	return framed
}

// isDevtoolsPanel: extension addresses start at the extension's root, so the name alone has to tell the page.
func (references *projectReferences) isDevtoolsPanel(page string) bool {
	name := strings.ToLower(tspath.GetBaseFileName(page))
	if name == indexPage {
		return false
	}
	panels := 0
	for _, mention := range references.mentionsOf(page) {
		if !panelAddress.MatchString(before(mention, longestCallContext)) {
			return false
		}
		panels++
	}
	// Counting the pages walks all of them, so it waits until a panel is known.
	return panels > 0 && references.pagesNamed(name) == 1
}

func (references *projectReferences) pagesNamed(name string) int {
	count := 0
	for page := range references.pages {
		if tspath.GetBaseFileName(page) == name {
			count++
		}
	}
	return count
}

// isSentToFrame: the address travels in a property that a script gives to a frame it creates, and nothing else loads
// the page. A list of resources other sites may load, and a comparison, load nothing.
func (references *projectReferences) isSentToFrame(page string) bool {
	sent := false
	loadsOnlyFrame := func(mention pageMention) bool {
		if testFileName.MatchString(mention.file) || isListedResource(mention) || comparedAddress.MatchString(before(mention, longestCallContext)) {
			return true
		}
		if isFrameAddress(mention) {
			return true
		}
		property := sentAddress.FindStringSubmatch(before(mention, longestCallContext))
		if property == nil || !references.framedNames()[property[1]] {
			return false
		}
		sent = true
		return true
	}
	return references.everyMention(page, loadsOnlyFrame) && sent
}

func isListedResource(mention pageMention) bool {
	leading := mention.source[:mention.start]
	list := strings.LastIndex(leading, `"web_accessible_resources"`)
	return list >= 0 && !strings.Contains(leading[list:], "]")
}

var framedProperty = regexp.MustCompile(`^[\w$.]*(?:\.|\[\s*['"])([a-z]+[A-Z_]\w*)(?:['"]\s*\])?\s*(?:[;),\n]|$)`)

// The property is given an extension's address, or a type.
var givenProperty = regexp.MustCompile(`^['"]?\??\s*:\s*(?:string\b|[\w$.]*\bgetURL\()`)

// readFramedNames are the properties that scripts give to created frames as their source and use for nothing else. Any
// other use, such as taking the property out of a message by its bare name, may open the page.
func readFramedNames(fileSystem vfs.FS, files []string) map[string]bool {
	framed := map[string]bool{}
	eachScript(fileSystem, files, func(source string) {
		for _, name := range framedReads(source) {
			framed[name] = true
		}
	})
	if len(framed) == 0 {
		return framed
	}
	eachScript(fileSystem, files, func(source string) {
		reads := framedReads(source)
		for name := range framed {
			if hasOtherUse(source, name, reads) {
				delete(framed, name)
			}
		}
	})
	return framed
}

// Components hold scripts too.
var componentFileName = regexp.MustCompile(`(?i)\.(?:html?|vue|svelte|astro)$`)

func eachScript(fileSystem vfs.FS, files []string, visit func(source string)) {
	for _, file := range files {
		if scriptName.MatchString(file) || componentFileName.MatchString(file) {
			source, _ := system.ReadBoundedSource(fileSystem, file, "Page reference source")
			visit(withoutComments(source))
		}
	}
}

// framedReads are the properties given to created frames as their source, by where their name starts.
func framedReads(source string) map[int]string {
	reads := map[int]string{}
	if !strings.Contains(source, "iframe") {
		return reads
	}
	for _, frame := range createdFrame.FindAllStringSubmatch(source, -1) {
		written := regexp.MustCompile(`(?:^|[^\w$.])` + regexp.QuoteMeta(frame[1]) + `\s*\.\s*(?:src\s*=|setAttribute\(\s*['"]src['"]\s*,)\s*`)
		for _, found := range written.FindAllStringIndex(source, -1) {
			value := source[found[1]:min(len(source), found[1]+longestCallContext)]
			if name := framedProperty.FindStringSubmatchIndex(value); name != nil {
				reads[found[1]+name[2]] = value[name[2]:name[3]]
			}
		}
	}
	return reads
}

func hasOtherUse(source, name string, reads map[int]string) bool {
	for searched := 0; ; {
		start := strings.Index(source[searched:], name)
		if start < 0 {
			return false
		}
		start += searched
		searched = start + len(name)
		isPart := start > 0 && isWordByte(source[start-1]) || searched < len(source) && isWordByte(source[searched])
		if !isPart && reads[start] == "" && !givenProperty.MatchString(source[searched:min(len(source), searched+longestCallContext)]) {
			return true
		}
	}
}
