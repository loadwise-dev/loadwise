package system_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestARefusedComponentReadNamesTheFailure(t *testing.T) {
	disk := vfstest.FromMap(map[string]string{"/project/App.vue": "<template></template>"}, true)
	refused := testprogram.UnreadableFS{FS: disk, Paths: []string{"/project/App.vue"}}

	if _, err := system.ReadComponentSource(refused, "/project/App.vue", "Vue"); system.ErrorCode(err) != "EPERM" {
		t.Errorf("error %v", err)
	}
}
