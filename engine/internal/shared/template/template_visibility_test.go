package template

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestModuleHidingRequiresWinningDisplayDeclaration(t *testing.T) {
	document := &MarkupDocument{SourcePath: "/r/item.tsx", Text: "import $styles from './item.module.scss'"}
	for stylesheet, hidden := range map[string]bool{
		".item { display:none; display:block }":                      false,
		".item { display:none; all:unset }":                          false,
		".item { display:none!important; all:unset }":                true,
		".item { display:none!important; display:grid!important }":   false,
		".item { /* collapsed */ DISPLAY: NONE }":                    true,
		".item { visibility:hidden }":                                false,
		".item { display:none } .item-row, .items { display:block }": true,
		".item { display:none } .wrap .item { display:block }":       false,
		"@media (screen) { .item { display:none } }":                 false,
	} {
		files := vfstest.FromMap(map[string]string{"/r/item.module.scss": stylesheet}, true)
		if got := moduleHidesClass(document, files, "$styles", "item"); got != hidden {
			t.Errorf("%s: hidden = %v, want %v", stylesheet, got, hidden)
		}
	}
}

func TestResponsiveDisplayUtilities(t *testing.T) {
	for _, classes := range []string{"hidden sm:inline-grid", "hidden md:flow-root", "d-none d-md-table-cell", "hidden lg:table-row-group"} {
		if HasHidingClass(classes) {
			t.Errorf("treated %q as permanently hidden", classes)
		}
	}
	if !HasHidingClass("hidden sm:table-fixed") {
		t.Error("a table-layout class does not override display")
	}
}

func TestVueScopedDisplayIgnoresPropertyAndValueCase(t *testing.T) {
	result := vueClassDisplay("<style scoped>.Box { DISPLAY: NONE; }</style>")
	if result == nil || !result.Hidden.Has("Box") || result.Hidden.Has("box") {
		t.Fatal("expected only the original case-sensitive class name")
	}
}
