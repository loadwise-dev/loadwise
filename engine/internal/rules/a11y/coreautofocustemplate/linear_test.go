package coreautofocustemplate

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestVueTemplateStartIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { vueTemplateStart(jsretest.Hostile("<a "), false) })
	jsretest.FinishesSoon(t, func() { vueTemplateStart(jsretest.Hostile("<a></a>"), false) })
}
