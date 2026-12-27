package flowskips

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestRecordUnparsedFileLeavesOutAppleDoubleCompanions(t *testing.T) {
	const companion = "\x00\x05\x16\x07\x00\x02\x00\x00Mac OS X        "
	environment := &Environment{
		CurrentDirectory: "/repo",
		FS: vfstest.FromMap(map[string]string{
			"/repo/._b.js":      companion,
			"/repo/._source.js": "const x = (;\n",
			"/repo/binary.js":   companion,
		}, true),
	}
	sink := &recorder{}
	skipped := &coveragenotes.SkippedFiles{}
	for _, name := range []string{"._b.js", "._source.js", "binary.js"} {
		RecordUnparsedFile(environment, sink, skipped, UnparsedFile{Filename: "/repo/" + name, Failures: []SyntaxFailure{{Code: 1127, Line: 0}}, Describe: describeAs(name)})
	}
	files := []string{}
	for _, entry := range skipped.Entries {
		files = append(files, entry.File)
	}
	if len(files) != 2 || files[0] != "._source.js" || files[1] != "binary.js" || len(sink.notes) != 2 {
		t.Errorf("listed %v with notes %+v", files, sink.notes)
	}
}
