package queryloops

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestIncludedListRequiresManualBatching(t *testing.T) {
	const code = `async function read(parent: any) {
  for (const row of parent.items) {
    const notes = await prisma.note.findMany({ where: { itemId: row.id } });
    use(notes);
  }
}`
	file := sitefix.NewFile("items.ts", "/project/items.ts", code, nil)
	offset := strings.Index(code, "findMany")
	input := sitefix.Input{File: file, Node: sitefix.NodeAt(file, offset), Offset: offset, Finding: jsv.NewObject()}
	if prismaQueryInLoop(input) == nil {
		t.Fatal("expected the original lookup to qualify for batching")
	}
	input.Finding.Set("confidenceReason", evidence.PrismaSerialRowRead)
	if prismaQueryInLoop(input) != nil {
		t.Fatal("a confirmed included-list lookup needs a snapshot review")
	}
}
