package template

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestStyleAndRawBlockReadingIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { vueClassDisplay("<style scoped>" + jsretest.Hostile(".a{display:none} ") + "</style>") })
	jsretest.FinishesSoon(t, func() { MaskJinja(jsretest.Hostile("{% raw %}{% endraw %}")) })
}
