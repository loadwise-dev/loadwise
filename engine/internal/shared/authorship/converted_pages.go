package authorship

import (
	"html"
	"net/url"
	"path"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var (
	markdownHeading = regexp.MustCompile(`(?m)^(#{1,6})[ \t]+(.+?)[ \t#]*\r?$`)
	identifiedTitle = regexp.MustCompile(`<h([1-6]) id="([^"]+)">([\s\S]*?)</h[1-6]>`)
	codeFence       = regexp.MustCompile("(?ms)^```.*?^```")
	codeSample      = regexp.MustCompile(`(?is)<pre\b[^>]*>.*?</pre>`)
	markdownLink    = regexp.MustCompile(`(!?)\[([^\]]*)\]\([^)]*\)`)
	markdownMarkup  = regexp.MustCompile("[<$\\[\\]]")
	notLetter       = regexp.MustCompile(`[^\p{L}]+`)
	slugDropped     = regexp.MustCompile(`[^\p{L}\p{N}\s_.-]+`)
)

// Less prose than this many letters is easily the same in two files that people keep apart.
const minConvertedLetters = 20

// isConvertedMarkdown wants the page to repeat every heading of the Markdown file of its name, each with the identifier
// that a converter derives from the text, and every line of prose. Nobody types such identifiers for every heading, but
// a page with a single one can stand beside notes about the same subject.
func (copies *Judge) isConvertedMarkdown(file, text string) bool {
	source := strings.TrimSuffix(path.Base(file), path.Ext(file)) + ".md"
	if !copies.besides(file, source) || !strings.Contains(text, " id=") {
		return false
	}
	fenced := copies.text(path.Join(path.Dir(file), source))
	markdown := codeFence.ReplaceAllString(fenced, "")
	written := markdownHeading.FindAllStringSubmatch(markdown, -1)
	converted := identifiedTitle.FindAllStringSubmatch(text, -1)
	if len(written) == 0 || len(written) != len(converted) {
		return false
	}
	for index, heading := range written {
		level, identifier, title := converted[index][1], converted[index][2], plainTitle(converted[index][3])
		if int(level[0]-'0') != len(heading[1]) || title != plainTitle(heading[2]) || !isSlugOf(identifier, title) {
			return false
		}
	}
	compared, repeated := repeatedProse(markdown, text)
	// A page that is almost all code samples has its words inside the fences.
	return repeated && (compared >= minConvertedLetters || compared+repeatedCode(fenced, text) >= minConvertedLetters)
}

// repeatedProse counts the letters of the prose, and is false when the page lacks a line of it. It compares the letters
// only, because converters change quotes, entities and line ends. Links with a reference and embedded HTML do not count.
func repeatedProse(markdown, page string) (compared int, repeated bool) {
	shown := lettersOf(plainTitle(page))
	for line := range strings.Lines(markdown) {
		line = markdownLink.ReplaceAllStringFunc(line, linkText)
		if strings.HasPrefix(line, "#") || markdownMarkup.MatchString(line) {
			continue
		}
		letters := lettersOf(html.UnescapeString(line))
		if !strings.Contains(shown, letters) {
			return 0, false
		}
		compared += len([]rune(letters))
	}
	return compared, true
}

// repeatedCode counts the letters of the fenced code, or nothing when the page does not show one of its lines as a
// sample. A page that runs the same code in a script is a demo kept beside its notes.
func repeatedCode(markdown, page string) int {
	shown, compared := lettersOf(plainTitle(strings.Join(codeSample.FindAllString(page, -1), "\n"))), 0
	for _, block := range codeFence.FindAllString(markdown, -1) {
		lines := strings.Split(block, "\n")
		for _, line := range lines[1 : len(lines)-1] {
			letters := lettersOf(line)
			if !strings.Contains(shown, letters) {
				return 0
			}
			compared += len([]rune(letters))
		}
	}
	return compared
}

// linkText keeps the words of a link. The words of a picture end up in an attribute.
func linkText(link string) string {
	match := markdownLink.FindStringSubmatch(link)
	if match[1] != "" {
		return ""
	}
	return match[2]
}

func lettersOf(text string) string { return notLetter.ReplaceAllString(strings.ToLower(text), "") }

// plainTitle drops the markup of either notation, so that both sides compare by their words.
func plainTitle(title string) string {
	title = html.UnescapeString(markupTag.ReplaceAllString(title, ""))
	return strings.Join(strings.Fields(strings.NewReplacer("`", "", "*", "", "\\", "").Replace(title)), " ")
}

// isSlugOf compares the letters only, because converters differ in what they do with punctuation.
func isSlugOf(identifier, title string) bool {
	decoded, err := url.PathUnescape(identifier)
	if err != nil {
		return false
	}
	return slugLetters(decoded) == slugLetters(title)
}

func slugLetters(text string) string {
	text = slugDropped.ReplaceAllString(strings.ToLower(text), "")
	return strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(text)
}
