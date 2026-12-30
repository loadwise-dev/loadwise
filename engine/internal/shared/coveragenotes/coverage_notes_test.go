package coveragenotes

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

type recordedNote struct{ key, line string }

type recorder struct{ notes []recordedNote }

func BenchmarkSkippedFileLookup(benchmark *testing.B) {
	entry := model.SkippedFile{File: "packages/application/src/components/legacy.js", Reason: "Flow syntax is not supported"}
	skipped := &SkippedFiles{Entries: []model.SkippedFile{entry}}
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		if !IsSkippedFileRecorded(skipped, entry) {
			benchmark.Fatal("missing recorded entry")
		}
	}
}

func (r *recorder) Note(line string) { r.notes = append(r.notes, recordedNote{"", line}) }
func (r *recorder) NoteOnce(key string, line string) {
	r.notes = append(r.notes, recordedNote{key, line})
}

func TestNoteUnreadable(t *testing.T) {
	sink := &recorder{}
	NoteUnreadable(sink, UnreadableNote{Code: "ENOENT", Location: "a", Consequence: "c"})
	NoteUnreadable(sink, UnreadableNote{Code: "ENOTDIR", Location: "a", Consequence: "c"})
	NoteUnreadable(sink, UnreadableNote{Code: "EISDIR", Location: "a", Consequence: "c", AbsentCodes: []string{"EISDIR"}})
	NoteUnreadable(sink, UnreadableNote{Code: "EACCES", Location: "schema.prisma", Consequence: "skipped that schema"})
	NoteUnreadable(sink, UnreadableNote{Location: "x", Consequence: "left it out"})
	want := []recordedNote{
		{`["skipped that schema","EACCES"]`, "Note: could not read schema.prisma (EACCES); skipped that schema."},
		{`["left it out",null]`, "Note: could not read x (undefined); left it out."},
	}
	if !reflect.DeepEqual(sink.notes, want) {
		t.Fatalf("notes %+v, want %+v", sink.notes, want)
	}
}

func TestRecordSkippedFileListsOnce(t *testing.T) {
	sink := &recorder{}
	skipped := &SkippedFiles{}
	entry := model.SkippedFile{File: "a.ts", Reason: "broken"}
	RecordSkippedFile(sink, skipped, entry, "first")
	RecordSkippedFile(sink, skipped, entry, "second")
	skipped.Entries = append(skipped.Entries, model.SkippedFile{File: "b.ts", Reason: "other"})
	if !IsSkippedFileRecorded(skipped, model.SkippedFile{File: "b.ts", Reason: "other"}) {
		t.Fatal("an entry appended by other code is found")
	}
	skipped.Entries = skipped.Entries[:0]
	if IsSkippedFileRecorded(skipped, entry) {
		t.Fatal("the index is rebuilt after the list shrank")
	}
	if !reflect.DeepEqual(sink.notes, []recordedNote{{"", "Note: first"}}) {
		t.Fatalf("notes %+v", sink.notes)
	}
}
