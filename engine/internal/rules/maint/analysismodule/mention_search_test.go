package analysismodule

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// mentionsIn searches one text on its own.
func (search *mentionSearch) mentionsIn(file, text string) []fileMention {
	text = withoutTemplateComments(file, text)
	return search.mentionsAt(newMentionDocument(0, file, text), newWordTable(search.byWord, nil).placesIn(text))
}

func (search *nameSearch) namesIn(file, text string) []writtenName {
	return search.namesAt(newMentionDocument(0, file, text), newWordTable(nil, search.proofs).placesIn(text))
}

func TestWordTableFindsOnlyWholeWords(t *testing.T) {
	long := strings.Repeat("a", maxWordLength)
	table := newWordTable(map[string][]*mentionCandidate{"order-list": nil, "a": nil}, map[string]*soughtName{"openMenu": nil, long: nil})
	text := "a order-list, order-lists openMenu() xopenMenu " + long + " " + long + "a"
	var found []string
	for _, place := range table.placesIn(text) {
		found = append(found, text[place.start:place.end])
	}
	if want := []string{"a", "order-list", "openMenu", long}; !slices.Equal(found, want) {
		t.Fatalf("found %q, want %q", found, want)
	}
}

// Whichever worker is ahead, the first document in the order of the project is the one that is reported.
func TestTheFirstMentionIsReported(t *testing.T) {
	const documents = 200
	files := map[string]string{"/repo/src/lost-worker.js": "export const lostWorker = 1;\n"}
	inventory := []string{"src/lost-worker.js"}
	for index := range documents {
		file := fmt.Sprintf("scripts/run%03d.sh", index)
		inventory, files["/repo/"+file] = append(inventory, file), "echo start\n"
		if index >= 20 {
			files["/repo/"+file] += "node src/lost-worker.js\n"
		}
	}
	finding := rule.NewFinding("src/lost-worker.js", 1, 1, "unreferenced-file", "message")
	project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(files, true), host: ScanHost{WorkerLimit: 8}}
	explainMentionedFiles(project, inventory, []*rule.Finding{finding}, nil)
	if reason := finding.String("contextualReason"); !strings.HasPrefix(reason, "scripts/run020.sh:2 ") {
		t.Fatalf("reason is %q", reason)
	}
}

func TestAnEarlierDocumentSettlesASearch(t *testing.T) {
	var first firstDocument
	if first.isBefore(5) {
		t.Fatal("nothing was found yet")
	}
	first.lower(7)
	first.lower(3)
	first.lower(5)
	if first.isBefore(3) || !first.isBefore(4) {
		t.Fatal("the first document is 3")
	}
}

// A file that uses its own name says nothing, so the search for that name goes on.
func TestOwnFileDoesNotSettleAName(t *testing.T) {
	proof := &disuseProof{finding: rule.NewFinding("src/menu.js", 1, 1, "unreferenced-file", "message"), names: []string{"openOrderPanel"}}
	search := newNameSearch([]*disuseProof{proof})
	documents := []string{"src/menu.js", "views/page.html"}
	written := make([][]writtenName, len(documents))
	for index, file := range documents {
		text := "<a onclick=\"openOrderPanel()\">"
		written[index] = search.namesAt(newMentionDocument(index, file, text), newWordTable(nil, search.proofs).placesIn(text))
	}
	search.addUses(documents, written)
	if !strings.HasPrefix(proof.use, "views/page.html:1 ") {
		t.Fatalf("use is %q", proof.use)
	}
}
