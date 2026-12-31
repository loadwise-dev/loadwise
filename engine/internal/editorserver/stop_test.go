package editorserver

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"weak"
)

func TestASecondCloseWaitsForTheScansOfTheFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := noticeServer()
		scan := make(chan struct{})
		session := &scanSession{running: scan}
		session.disposed, session.dispose_ = context.WithCancel(context.Background())
		s.folders = []*folderState{{root: "shop", session: session}}
		stopped := make(chan struct{})
		go func() {
			s.loop.run()
			close(stopped)
		}()
		s.loop.post(s.close)
		s.loop.post(s.close)
		synctest.Wait()
		select {
		case <-stopped:
			t.Error("the server stopped before its scan ended")
		default:
		}
		close(scan)
		<-stopped
	})
}

// hiddenByItsFix publishes a finding whose fix the unsaved buffer already holds.
func hiddenByItsFix(t *testing.T) (*server, *folderState, *openDocument) {
	t.Helper()
	s, _, folder := fixture(t, map[string]string{"a.ts": "slow();\n"})
	fixed := fixedBy(reportedAt("a.ts", 1, 1, "batch", "Batch this call."), changeOf("a.ts", 1, "slow();", "fast();"))
	folder.session.reportList = []*checkerReport{report(perfSource, fixed)}
	open := showUnsaved(s, folder, "a.ts", "fast();\n", 2)
	s.republish(folder)
	return s, folder, open
}

func TestAnAppliedFixStaysHiddenAcrossRebuildsUntilItIsUndone(t *testing.T) {
	s, folder, open := hiddenByItsFix(t)
	visible := func() int { return len(s.entriesFor(open.uri)) }
	if len(folder.entries) != 1 || visible() != 0 {
		t.Fatal(len(folder.entries), visible())
	}
	s.republishAll(false)
	if visible() != 0 {
		t.Error("a rebuild shows a finding whose fix is applied")
	}
	open.text, open.version = "slow();\n", 3
	s.refreshAppliedFixes(filepath.Join(folder.root, "a.ts"))
	if visible() != 1 {
		t.Error("an undone fix keeps its finding hidden")
	}
}

func TestARebuildFreesTheEntriesItReplaces(t *testing.T) {
	s, folder, _ := hiddenByItsFix(t)
	replaced := weak.Make(folder.entries[0])
	s.republishAll(false)
	waitFor(t, "the replaced entry to be freed", func() bool {
		runtime.GC()
		return replaced.Value() == nil
	})
	runtime.KeepAlive(s)
}
