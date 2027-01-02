package ormprisma

import (
	"slices"
	"testing"
)

func TestPrismaSerialRowRead(t *testing.T) {
	const rows = `{where:{user, name:"owner"}, select:{team:true}}`
	const count = `const matches = await prisma.member.count({where:{team:row.team, name:"owner"}}); if (matches === 1) return true;`
	for _, example := range []struct {
		name, source, body string
		proven             bool
	}{
		{"per-row count", rows, count, true},
		{"per-row lookup", rows, `await prisma.member.findFirst({where:{team:row.team}});`, true},
		{"limited", `{take:2}`, count, false},
		{"missing key", `{select:{user:true}}`, count, false},
		{"hidden limit", `{...options}`, count, false},
		{"unique", `{where:{email:user}}`, count, false},
		{"compound key", `{where:{team:user,user}}`, count, false},
		{"short key list", `{where:{id:{in:["a","b"]}}}`, count, false},
		{"independent", rows, `await prisma.member.count({where:{team:user}});`, false},
		{"overridden", rows, `await prisma.member.count({where:{team:row.team,...options}});`, false},
		{"shadowed", rows, `{const row = options; await prisma.member.count({where:{team:row.team}});}`, false},
		{"delayed", rows, `queue(async () => { await prisma.member.count({where:{team:row.team}}); });`, false},
		{"write", rows, `await prisma.member.deleteMany({where:{team:row.team}});`, false},
	} {
		source := "declare const prisma: any;\nexport async function read(user: string, options: any) {\n" +
			" const rows = await prisma.member.findMany(" + example.source + ");\n" +
			" for (const row of rows) { " + example.body + " }\n}"
		for _, proofOnly := range []bool{false, true} {
			got := confirmedProofs(t, map[string]string{"prisma/schema.prisma": countSchema, "main.ts": source}, proofOnly)
			if slices.Contains(got, "prisma-query-in-loop:4") != example.proven {
				t.Errorf("%s, proofOnly=%v: confirmed %v, want loop proof %v", example.name, proofOnly, got, example.proven)
			}
		}
	}
}
