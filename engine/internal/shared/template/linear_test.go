package template

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestStyleAndRawBlockReadingIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { vueClassDisplay("<style scoped>" + jsretest.Hostile(".a{display:none} ") + "</style>") })
	jsretest.FinishesSoon(t, func() { MaskJinja(jsretest.Hostile("{% raw %}{% endraw %}")) })
}

func TestColumnsOfOneLongLineAreLinear(t *testing.T) {
	text := jsretest.Hostile("é😀x ")
	columns := columnCursor{text: text}
	jsretest.FinishesSoon(t, func() {
		for column, offset := range []int{0, 2, 6, 7, 8} {
			units := []int{0, 1, 3, 4, 5}[column]
			if got := columns.byteOffset(0, 1, units); got != offset {
				t.Errorf("column %d: %d, want %d", units, got, offset)
			}
		}
		for column := 5; column < len(text)/2; column += 5 {
			columns.byteOffset(0, 1, column)
		}
	})
}
