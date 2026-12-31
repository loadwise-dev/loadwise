package coreautofocus

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Vue resolves `<chart>` to a component registered as `Chart`. A name HTML or SVG already has stays the native element.
var nativeElementNames = map[string]bool{}

func init() {
	for _, name := range strings.Fields("a abbr address area article aside audio b base bdi bdo blockquote body br button " +
		"canvas caption cite code col colgroup data datalist dd del details dfn dialog div dl dt em embed fieldset figcaption " +
		"figure footer form h1 h2 h3 h4 h5 h6 head header hgroup hr html i iframe img input ins kbd label legend li link main " +
		"map mark menu meta meter nav noscript object ol optgroup option output p param picture pre progress q rp rt ruby s " +
		"samp script search section select slot small source span strong style sub summary sup svg table tbody td template " +
		"textarea tfoot th thead time title tr track u ul var video wbr circle defs ellipse g line path polygon polyline rect " +
		"symbol text tspan use marker mask pattern filter image view stop") {
		nativeElementNames[name] = true
	}
}

var vueDefaultImport = regexp.MustCompile(`(?m)^\s*import\s+([A-Z]\w*)\s+from\s+['"][^'"]+\.vue['"]`)

type vueComponentNamesKey struct{}

// Only an element handed no content counts: one that wraps content mostly shows that content.
func isRegisteredVueComponent(document *template.MarkupDocument, element *template.MarkupElement) bool {
	tag := element.TagName
	if !strings.HasSuffix(document.File, ".vue") || nativeElementNames[tag] || len(element.Children) > 0 {
		return false
	}
	names := document.Memo(vueComponentNamesKey{}, func() any {
		imported := map[string]bool{}
		for _, match := range vueDefaultImport.FindAllStringSubmatch(document.Text, -1) {
			imported[strings.ToLower(match[1])] = true
		}
		return imported
	}).(map[string]bool)
	return names[tag]
}
