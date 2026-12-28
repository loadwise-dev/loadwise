package orminstance

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestOffsetPlaceholderIndexIsLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { offsetPlaceholderIndex(jsretest.Hostile("/* "), false) })
	jsretest.FinishesSoon(t, func() { offsetPlaceholderIndex(jsretest.Hostile("'\\"), false) })
}
