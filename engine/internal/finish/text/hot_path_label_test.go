package text

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestOnlyInformativeHotPathRanksAreLabelled(t *testing.T) {
	for rank, want := range map[string]string{"request": "request path", "unknown": "", "": ""} {
		hotPath := jsv.NewObject()
		hotPath.Set("rank", rank)
		finding := jsv.NewObject()
		finding.Set("hotPath", hotPath)
		if got := hotPathLabel(finding); got != want {
			t.Errorf("%q: %q, want %q", rank, got, want)
		}
	}
}
