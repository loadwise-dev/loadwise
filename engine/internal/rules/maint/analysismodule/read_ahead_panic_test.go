package analysismodule

import "testing"

func TestAPanicOfReadingAheadReachesTheScan(t *testing.T) {
	wait := readAhead(ScanHost{WorkerLimit: 2, ReadAhead: func(string) { panic("broken read") }}, "/repo", []string{"a.ts", "b.ts"})
	defer func() {
		if failure := recover(); failure != "broken read" {
			t.Errorf("the scan saw %v", failure)
		}
	}()
	wait()
}
