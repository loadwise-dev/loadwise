package analysismodule

import (
	"slices"
	"strconv"
	"sync"
	"testing"
)

func TestReadAheadReadsEveryFileOnce(t *testing.T) {
	files := make([]string, 50)
	for index := range files {
		files[index] = strconv.Itoa(index) + ".ts"
	}
	var mutex sync.Mutex
	var read []string
	readAhead(ScanHost{WorkerLimit: 2, ReadAhead: func(filename string) {
		mutex.Lock()
		defer mutex.Unlock()
		read = append(read, filename)
	}}, "/repo", files)()
	want := make([]string, len(files))
	for index, file := range files {
		want[index] = platformJoin("/repo", file)
	}
	slices.Sort(want)
	slices.Sort(read)
	if !slices.Equal(read, want) {
		t.Fatalf("read %v", read)
	}
}
