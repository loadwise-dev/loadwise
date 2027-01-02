package ormprisma

import (
	"slices"
	"strings"
	"testing"
)

func TestIncludedPrismaListRead(t *testing.T) {
	const schema = `model Order {
  id Int @id
  items Item[]
  allNotes Note[]
  labels String[]
}
model Item {
  id Int @id
  orderId Int
  order Order @relation(fields: [orderId], references: [id])
  notes Note[]
}
model Note {
  id Int @id
  itemId Int
  orderId Int
  order Order @relation(fields: [orderId], references: [id])
  item Item @relation(fields: [itemId], references: [id])
}`
	const imports = `import { prisma } from "@project/db";
`
	const helper = `export const load = async (id: number) => {
  const order = await prisma.order.findFirst({
    where: { id }, include: { items: { include: { notes: true }, orderBy: { id: "asc" } } }
  });
  if (!order) throw Error();
  return { ...order, label: order.id };
};`
	const read = `export async function list(id: number) {
  const order = await load(id);
  for (const item of order.items) {
    const notes = await prisma.note.findMany({where:{itemId:item.id}});
    use(notes);
  }
}`
	check := func(name string, files map[string]string, confirmed bool) {
		t.Helper()
		for _, proofOnly := range []bool{false, true} {
			got := confirmedProofs(t, files, proofOnly)
			if slices.Contains(got, "prisma-query-in-loop:6") != confirmed {
				t.Errorf("%s proofOnly=%v: confirmed %v", name, proofOnly, got)
			}
		}
	}
	for _, sample := range []struct {
		name, before, after string
		confirmed           bool
	}{
		{"helper", "", "", true},
		{"direct with parent list", "load(id)", "prisma.order.findUnique({where:{id},include:{items:true,allNotes:true}})", true},
		{"direct with nested list", "load(id)", "prisma.order.findUnique({where:{id},include:{items:{include:{notes:true}}}})", true},
		{"direct child list alone", "load(id)", "prisma.order.findUnique({where:{id},include:{items:true}})", false},
		{"helper child list alone", "include: { notes: true }, ", "", false},
		{"helper unrelated list", "notes: true", "labels: true", false},
		{"helper excluded target", "notes: true", "notes: false", false},
		{"helper overridden target", "notes: true", "notes: true, ...other", false},
		{"helper filtered target", "notes: true", "notes: { where: { archived: false } }", false},
		{"helper direct target", "items: { include: { notes: true },", "allNotes: true, items: {", true},
		{"capped", "orderBy:", "take:2, orderBy:", false},
		{"unknown cap", "orderBy:", "...config, orderBy:", false},
		{"helper override", "label: order.id", "items: []", false},
		{"unknown override", "label: order.id", "...overrides", false},
		{"early return", "throw Error()", "return {items:[]}", false},
		{"list mutation", "for (const item", "order.items.length = 1; for (const item", false},
		{"alias", "for (const item", "consume(order); for (const item", false},
		{"not included", "items: { include", "other: { include", false},
		{"not a foreign key", "itemId:item.id", "id:item.id", false},
		{"different key", "itemId:item.id", "itemId:item.orderId", false},
		{"ambiguous filter", "itemId:item.id", "itemId:item.id,...options", false},
		{"conditional", "const notes = await", "const notes = cached ?? await", false},
		{"transaction callback", read, "prisma.$transaction(" + strings.TrimPrefix(read, "export ") + ");", false},
		{"transaction client", "prisma.note", "tx.note", false},
		{"unresolved helper", "load(id)", "other(id)", false},
	} {
		files := map[string]string{
			"pnpm-workspace.yaml":     "packages: ['db']",
			"db/package.json":         `{"name":"@project/db"}`,
			"db/prisma/schema.prisma": schema,
			"helper.ts":               imports + strings.Replace(helper, sample.before, sample.after, 1),
			"main.ts":                 imports + "import {load} from './helper';\n" + strings.Replace(read, sample.before, sample.after, 1),
		}
		check(sample.name, files, sample.confirmed)
	}
	const client = "export declare const prisma: any;"
	files := map[string]string{
		"pnpm-workspace.yaml":                 "packages: ['db']",
		"db/package.json":                     `{"name":"@project/db"}`,
		"db/prisma/schema.prisma":             schema,
		"services/helper.ts":                  imports + helper,
		"main.ts":                             imports + "import {load} from './services/helper';\n" + read,
		"node_modules/@project/db/index.d.ts": client,
	}
	check("same resolved client", files, true)
	files["services/node_modules/@project/db/index.d.ts"] = client
	check("different resolved clients", files, false)
	delete(files, "node_modules/@project/db/index.d.ts")
	check("only one resolved client", files, false)
	delete(files, "services/node_modules/@project/db/index.d.ts")
	files["other/package.json"] = files["db/package.json"]
	check("ambiguous workspace package", files, false)
}
