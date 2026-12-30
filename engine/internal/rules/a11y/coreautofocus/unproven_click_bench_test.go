package coreautofocus

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestClosingHandlerDependsOnLayerContent(t *testing.T) {
	document := template.TemplateDocument("Menu.vue", "<div></div>", template.DialectVue, nil)
	context := &RuleContext{Document: document}
	for _, empty := range []bool{false, true, false} {
		if got := closesSomething("toggleMenu()", context, empty); got != empty {
			t.Errorf("toggle with empty=%v closes=%v, want %v", empty, got, empty)
		}
	}
}

// Pair a visible checkbox with one that only appears in bulk mode.
func BenchmarkUnprovenClickFile(b *testing.B) {
	const pairs = 16
	const row = `<div @click="toggleSelect(item)"><input type="checkbox" :checked="item.picked" @change="toggleSelect(item)"><b>{{ item.name }}</b></div>
`
	conditional := strings.Replace(row, "<input ", `<input v-if="bulkMode" `, 1)
	source := strings.Repeat(row+conditional, pairs)
	b.ReportAllocs()
	for b.Loop() {
		document := template.TemplateDocument("Selection.vue", source, template.DialectVue, nil)
		context := &RuleContext{Document: document}
		if len(document.Roots) != pairs*2 {
			b.Fatalf("expected %d rows, got %d", pairs*2, len(document.Roots))
		}
		for index, root := range document.Roots {
			if contextual := unprovenClick(root, context) != ""; contextual != (index%2 == 0) {
				b.Fatalf("row %d contextual = %v", index, contextual)
			}
		}
	}
}
