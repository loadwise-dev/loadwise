package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var (
	velocityComments  = regexp.MustCompile(`(?s)#\*.*?\*#|##[^\n]*`)
	razorComments     = regexp.MustCompile(`(?s)@\*.*?\*@`)
	serverComments    = regexp.MustCompile(`(?s)<%--.*?--%>|%\{--.*?--\}%`)
	freemarkerComment = regexp.MustCompile(`(?s)<#--.*?-->`)
	makoComments      = regexp.MustCompile(`(?m)^[ \t]*##[^\n]*|(?s:<%doc>.*?</%doc>)`)
	latteComments     = regexp.MustCompile(`(?s)\{\*.*?\*\}`)
	goComments        = regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}`)
	pebbleComments    = regexp.MustCompile(`(?s)\{#.*?#\}`)
	clojureComments   = regexp.MustCompile(`(?m)^[ \t]*;[^\n]*|;;[^\n]*`)
)

var commentsByExtension = map[string]*regexp.Regexp{
	".vm": velocityComments, ".vtl": velocityComments, ".razor": razorComments,
	".jsp": serverComments, ".jspf": serverComments, ".tag": serverComments, ".tagx": serverComments, ".gsp": serverComments,
	".ftl": freemarkerComment, ".ftlh": freemarkerComment, ".ftlx": freemarkerComment, ".mako": makoComments,
	".latte": latteComments, ".gotmpl": goComments, ".peb": pebbleComments, ".pebble": pebbleComments,
	".clj": clojureComments, ".cljs": clojureComments, ".cljc": clojureComments,
}

// withoutTemplateComments blanks what a template or ClojureScript comments out and keeps the lines where they are.
func withoutTemplateComments(file, text string) string {
	comments := commentsByExtension[strings.ToLower(nodepath.Posix.Extname(file))]
	if comments == nil {
		return text
	}
	return comments.ReplaceAllStringFunc(text, func(comment string) string {
		blank := []byte(comment)
		for index := range blank {
			if blank[index] != '\n' {
				blank[index] = ' '
			}
		}
		return string(blank)
	})
}

// In these templates a path that stands in running text is prose.
var quotedPathTemplates = map[string]bool{
	".vm": true, ".vtl": true, ".ftlh": true, ".ftlx": true, ".jspf": true, ".tag": true, ".tagx": true, ".razor": true,
	".templ": true, ".gotmpl": true, ".gsp": true, ".peb": true, ".pebble": true, ".latte": true, ".mako": true,
	".marko": true, ".hamlc": true, ".mst": true,
}

func needsQuotedPath(file string) bool {
	return quotedPathTemplates[strings.ToLower(nodepath.Posix.Extname(file))]
}

func (document *mentionDocument) inQuotesOrAttribute(position int) bool {
	line := document.lineBefore(position)
	return strings.HasSuffix(line, "=") || strings.Count(line, `"`)%2 == 1 || strings.Count(line, "'")%2 == 1
}
