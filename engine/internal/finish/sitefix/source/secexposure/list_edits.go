// Port of lib/security/site-fixes/list-edits.ts.
package secexposure

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func removeListItem(source *ast.SourceFile, items []*ast.Node, item *ast.Node) (sitefix.Edit, bool) {
	if len(items) < 2 {
		return sitefix.Edit{}, false
	}
	index := slices.Index(items, item)
	if index < 0 {
		return sitefix.Edit{}, false
	}
	text := source.Text()
	isLast := index == len(items)-1
	var start, end int
	if isLast {
		start = items[index-1].End()
		end = item.End()
	} else {
		start = fixkit.Start(source, item)
		end = fixkit.Start(source, items[index+1])
	}
	between := text[start:end]
	if strings.Contains(between, "//") || strings.Contains(between, "/*") {
		return sitefix.Edit{}, false
	}
	return sitefix.Edit{Start: start, End: end, NewText: ""}, true
}
