package lwconfig

import (
	"strconv"
	"testing"
)

// scanChangedFiles of scan-changed.ts: a change of parallelFrom files or more takes the full scan.
func TestLargeChangeKeepsTheOptionsOfAFullScan(t *testing.T) {
	root := t.TempDir()
	settings, err := LoadWith(LoadOptions{Directory: root, Cwd: root, Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		files       int
		changedMode bool
	}{
		{MaintainabilityParallelFrom - 1, true},
		{MaintainabilityParallelFrom, false},
	} {
		changed := make([]string, test.files)
		for index := range changed {
			changed[index] = "file" + strconv.Itoa(index) + ".js"
		}
		_, options, err := MaintPayload(MaintPayloadInput{Settings: settings, Root: root, ChangedFiles: changed})
		if err != nil {
			t.Fatal(err)
		}
		if _, changedMode := options.Get("mayEnableRule"); changedMode != test.changedMode {
			t.Errorf("%d changed files: changed mode %v", test.files, changedMode)
		}
	}
}
