package relcore

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestAManifestSavedWithAByteOrderMarkIsReadAsItsJsonValue(t *testing.T) {
	read := CreateManifestReader(vfstest.FromMap(map[string]string{"/app/package.json": "\uFEFF" + `{"type":"module"}`}, true))
	encoded, err := json.Marshal(read("/app/package.json"))
	if err != nil || string(encoded) != `{"type":"module"}` {
		t.Errorf("manifest = %s (%v)", encoded, err)
	}
}
