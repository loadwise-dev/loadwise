package serviceloops

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestReadBatchPreservesResolvedValues(t *testing.T) {
	const read = "const user = await prisma.user.findUnique({ where: { id } }); "
	const readMany = "const users = await prisma.user.findMany({ where: { ownerId: id } }); "
	for _, example := range []struct {
		name string
		body string
		ok   bool
	}{
		{"direct query", "return prisma.user.findUnique({ where: { id } });", true},
		{"resolved row", read + "return user;", true},
		{"array mapping", readMany + "return users.map(user => user.name);", true},
		{"potentially async transform", read + "return enrich(user);", false},
		{"thenable through alias", read + "const enriched = enrich(user); return enriched;", false},
		{"promise in one branch", read + "if (user) return enrich(user); return null;", false},
		{"method on one row", read + "return user.map(format);", false},
		{"promise returning array", readMany + "return Promise.all(users.map(enrich));", false},
	} {
		t.Run(example.name, func(t *testing.T) {
			code := "async function lookup(id: number) { " + example.body + " }"
			file := sitefix.NewFile("users.ts", "/project/users.ts", code, nil)
			callee := calleeHelper{file: file, declaration: file.Source.Statements.Nodes[0]}
			if got := planReadBatch(callee, "prisma", true) != nil; got != example.ok {
				t.Errorf("read plan available = %v, want %v", got, example.ok)
			}
		})
	}
}
