// Port of lib/accessibility/template-tag-tables.ts.
// HTML element classification and tag-closure tables used by the template parser.
package template

import (
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
)

// VoidElements is voidElements.
var VoidElements = jskit.NewSet(
	"img",
	"input",
	"br",
	"meta",
	"link",
	"area",
	"base",
	"col",
	"embed",
	"hr",
	"param",
	"source",
	"track",
	"wbr",
)

// rawTextElements: their content is text or code, never markup.
var rawTextElements = jskit.NewSet("script", "style", "textarea", "title")
var foreignContentRoots = jskit.NewSet("svg", "math")
var specialEndTagBoundaries = jskit.NewSet(strings.Split(
	"address applet area article aside base basefont bgsound blockquote body br button caption center col colgroup "+
		"dd details dir div dl dt embed fieldset figcaption figure footer form frame frameset h1 h2 h3 h4 h5 h6 head "+
		"header hgroup hr html iframe img input keygen li link listing main marquee menu meta nav noembed noframes "+
		"noscript object ol p param plaintext pre script search section select source style summary table tbody td "+
		"template textarea tfoot th thead title tr track ul wbr xmp",
	" ")...)
var buttonScopeBoundaries = jskit.NewSet(
	"applet",
	"caption",
	"html",
	"marquee",
	"object",
	"table",
	"td",
	"template",
	"th",
)

var paragraphClosers = []string{
	"address",
	"article",
	"aside",
	"blockquote",
	"details",
	"div",
	"dl",
	"fieldset",
	"figure",
	"footer",
	"form",
	"h1",
	"h2",
	"h3",
	"h4",
	"h5",
	"h6",
	"header",
	"hr",
	"main",
	"menu",
	"nav",
	"ol",
	"p",
	"pre",
	"section",
	"table",
	"ul",
}
var sectionGroup = []string{"td", "th", "tr", "thead", "tbody", "tfoot"}

// impliedClosures: opening the key tag closes an open element named in the value, for the HTML omitted-end-tag
// cases. Only membership and lookup are used, so a Go map is enough.
var impliedClosures = func() map[string]*jskit.Set[string] {
	closures := map[string]*jskit.Set[string]{
		"li":       jskit.NewSet("li"),
		"dt":       jskit.NewSet("dt", "dd"),
		"dd":       jskit.NewSet("dt", "dd"),
		"td":       jskit.NewSet("td", "th"),
		"th":       jskit.NewSet("td", "th"),
		"tr":       jskit.NewSet("td", "th", "tr"),
		"thead":    jskit.NewSet(sectionGroup...),
		"tbody":    jskit.NewSet(sectionGroup...),
		"tfoot":    jskit.NewSet(sectionGroup...),
		"option":   jskit.NewSet("option"),
		"optgroup": jskit.NewSet("option", "optgroup"),
	}
	for _, tag := range paragraphClosers {
		closures[tag] = jskit.NewSet("p")
	}
	return closures
}()

// serverTagMarkers are the server-side markers that can sit between attributes inside a tag, with the closer that ends
// each.
var serverTagMarkers = [][2]string{
	{"{{", "}}"},
	{"{%", "%}"},
	{"{#", "#}"},
	{"<%", "%>"},
	{"<?", "?>"},
}
