package queryloops

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestTypeormGroupedCountRequiresTransformerReview(t *testing.T) {
	const code = `import { In } from 'typeorm';
async function load(ids: number[]) {
  for (const id of ids) {
    const total = await userRepo.countBy({ id: id });
  }
}`
	file := sitefix.NewFile("users.ts", "/project/users.ts", code, nil)
	offset := strings.Index(code, "countBy")
	finding := jsv.NewObject(jsv.Member{Key: "message", Value: "TypeORM.Repository.countBy()"})
	fix := ormQueryInLoop(sitefix.Input{File: file, Node: sitefix.NodeAt(file, offset), Offset: offset, Finding: finding})
	if fix == nil || !strings.Contains(fix.Note, "transformer") {
		t.Fatalf("expected grouped count with transformer review, got %+v", fix)
	}
	if !sitefix.ValidFix(file, fix.Edits) {
		t.Errorf("invalid grouped count: %s", sitefix.ApplyEdits(code, fix.Edits))
	}
}
