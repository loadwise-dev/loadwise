package writes

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestRelationCountNeedsStableSelectionAndConsumedQuery(t *testing.T) {
	const count = "_count: { select: { posts: true } }"
	const include = "include: { " + count + " }"
	const query = "prisma.user.findMany({ take, " + include + " })"
	const page = "async function page(take: number) { return " + query + "; }"
	withOptions := func(options string) string { return strings.Replace(page, include, options, 1) }
	withFilter := func(where string) string {
		return withOptions("include: { _count: {select: {posts: {where: " + where + "}}} }")
	}
	const filteredPage = "async function page(prisma: PrismaClient, active: boolean) { const rows = await prisma.user.findMany({ take: 20, select: { id: true, _count: { select: { posts: { where: { published: active } } } } } }); return rows; }"
	changeFilter := func(before, after string) string { return strings.Replace(filteredPage, before, after, 1) }
	withBindings := func(bindings string) string {
		return "async function page(take: number) { const [" + bindings + "] = await prisma.$transaction([" + query + ", prisma.user.count()]); return rows; }"
	}
	withClientWrite := func(receiver, write string) string {
		return strings.NewReplacer("prisma.user", receiver+".user", "take,", "take: ("+write+", 20),").Replace(page)
	}
	schema := strings.NewReplacer("  posts Post[]", "  name String\n  posts Post[]\n  comments Comment[]", "model Post {", "model Post {\n  published Boolean").Replace(countSchema) +
		"model Comment {\n  id Int @id\n  authorId Int\n  author User @relation(fields: [authorId], references: [id])\n}\n"
	cases := []struct {
		name, source, want string
	}{
		{"overridden count", withOptions("include: { " + count + ", ...{_count: {select: {comments: true}}} }"), ""},
		{"overridden projection", withOptions(include + ", ...{include: {_count: {select: {comments: true}}}}"), ""},
		{"computed count", withOptions("include: { " + count + ", ['_count']: {select: {comments: true}} }"), ""},
		{"multiple counts", withOptions("select: { id: true, _count: {select: {posts: true, comments: true}} }"), "prisma.comment.groupBy"},
		{"filtered count", withOptions("include: { _count: {select: {posts: {where: {published: true}}}} }"), "{published: true}"},
		{"single boolean parameter", filteredPage, "AND: [{ authorId: { in: pageIds } }, { published: active }]"},
		{"optional boolean", changeFilter("active: boolean", "active?: boolean"), ""},
		{"untyped parameter", changeFilter("active: boolean", "active: any"), ""},
		{"reassigned boolean", changeFilter("const rows", "active = false; const rows"), ""},
		{"captured boolean", changeFilter("const rows", "queueMicrotask(() => { active = false; }); const rows"), ""},
		{"indirect write", changeFilter("const rows", "arguments[1] = false; const rows"), ""},
		{"shadowed boolean", changeFilter("const rows", "{ const active = state.current; const rows") + "}", ""},
		{"unawaited boolean", changeFilter("await prisma", "prisma"), ""},
		{"computed boolean", changeFilter("published: active", "[nextKey()]: active"), ""},
		{"nested literal filter", withFilter("{AND: [{published: true}, {id: {in: [1, 2]}}]}"), "{in: [1, 2]}"},
		{"undefined filter", withFilter("undefined"), ""},
		{"aliased filter", "const filter = {published: true}; " + withFilter("filter"), ""},
		{"changed filter", "let state = true; " + withFilter("{published: state}") + " const result = page(5); state = false;", ""},
		{"shorthand filter", withFilter("{published}"), ""},
		{"getter filter", withFilter("{published: state.value}"), ""},
		{"filter call", withFilter("{published: nextState()}"), ""},
		{"nested filter call", withFilter("{OR: [{published: nextState()}]}"), ""},
		{"spread filter", withFilter("{...conditions}"), ""},
		{"computed filter", withFilter("{[nextKey()]: true}"), ""},
		{"factory receiver", strings.Replace(page, "prisma.user", "getClient().user", 1), ""},
		{"nested factory receiver", strings.Replace(page, "prisma.user", "service().prisma.user", 1), ""},
		{"reassigned client", "let prisma = first; " + page + " const result = page(5); prisma = second;", ""},
		{"reassigned member", strings.Replace(page, "prisma.user", "db.prisma.user", 1) + " db.prisma = second;", ""},
		{"reassigned owner", strings.Replace(page, "prisma.user", "db.prisma.user", 1) + " db = second;", ""},
		{"bracket assignment", withClientWrite("db.prisma", "db['prisma'] = second"), ""},
		{"bracket owner", withClientWrite("db.connection.prisma", "db['connection'] = second"), ""},
		{"dynamic key", withClientWrite("db.prisma", "db[key] = second"), ""},
		{"dynamic owner", withClientWrite("db.connection.prisma", "db[key].prisma = second"), ""},
		{"deleted client", withClientWrite("db.prisma", "delete db['prisma']"), ""},
		{"this client", withClientWrite("this.prisma", "this['prisma'] = second"), ""},
		{"spaced member", withClientWrite("db.prisma", "db . prisma = second"), ""},
		{"unrelated key", withClientWrite("db.prisma", "db['audit'] = second"), "db.prisma.post.groupBy"},
		{"unrelated owner", withClientWrite("db.prisma", "other[key] = second"), "db.prisma.post.groupBy"},
		{"unrelated dynamic path", withClientWrite("db.connection.prisma", "db[key].audit = second"), "db.connection.prisma.post.groupBy"},
		{"dotted literal key", withClientWrite("db.connection.prisma", "db['connection.prisma'] = second"), "db.connection.prisma.post.groupBy"},
		{"unrelated assignment", page + " let value = 0; value = 1;", ".then(async ("},
		{"keeps other relation", withOptions("include: { comments: true, " + count + " }"), "comments: true"},
		{"hidden key", withOptions("omit: {id: true}, " + include), ""},
		{"shorthand omit", withOptions("omit, " + include), ""},
		{"shorthand omitted key", withOptions("omit: {id}, " + include), ""},
		{"aliased omit", withOptions("omit: hidden, " + include), ""},
		{"shorthand key", withOptions("select: { id, " + count + " }"), ""},
		{"spread hides key", withOptions("select: { ...{id: false}, name: true, " + count + " }"), ""},
		{"unrelated omission", withOptions("omit: {name: true}, " + include), "name: true"},
		{"explicitly kept", withOptions("omit: {id: false}, " + include), "id: false"},
		{"stored query", "async function page(take: number) { const query = " + query + "; return prisma.$transaction([query]); }", ""},
		{"stored batch", "async function page(take: number) { const batch = [" + query + "]; return prisma.$transaction(batch); }", ""},
		{"returned lazy query", strings.TrimPrefix(page, "async "), ""},
		{"async return", page, ".then(async ("},
		{"async arrow", "const page = async (take: number) => " + query + ";", ".then(async ("},
		{"awaited", "async function page(take: number) { const rows = await " + query + "; return rows; }", ".then(async ("},
		{"batch", "async function page(take: number) { const [rows] = await prisma.$transaction([" + query + "]); return rows; }", "const rows = pageRows.map"},
		{"plain siblings", withBindings("rows, total"), "const rows = pageRows.map"},
		{"omitted sibling before rows", "async function page(take: number) { const [, rows] = await prisma.$transaction([prisma.user.count(), " + query + "]); return rows; }", "const [, pageRows]"},
		{"omitted sibling after rows", withBindings("rows,,"), "const [pageRows,,]"},
		{"omitted page", "async function page(take: number) { const [, total] = await prisma.$transaction([" + query + ", prisma.user.count()]); return total; }", ""},
		{"dependent default", withBindings("rows, total = rows.length"), ""},
		{"independent default", withBindings("rows, total = 0"), ""},
		{"target default", withBindings("rows = [], total"), ""},
		{"nested default", withBindings("rows, {total = rows.length}"), ""},
		{"computed key", withBindings("rows, {[rows.length]: total}"), ""},
		{"rest binding", withBindings("rows, ...rest"), ""},
		{"preceding spread", "async function page(take: number) { const [a, b, rows] = await prisma.$transaction([...pair, " + query + "]); return rows; }", ""},
		{"preceding query", "async function page(take: number) { const [total, rows] = await prisma.$transaction([prisma.user.count(), " + query + "]); return rows; }", "const rows = pageRows.map"},
		{"following spread", "async function page(take: number) { const [rows, a, b] = await prisma.$transaction([" + query + ", ...pair]); return rows; }", "const rows = pageRows.map"},
	}
	for _, sample := range cases {
		t.Run(sample.name, func(t *testing.T) {
			files := sourcetest.NewProject(t, Builders(), map[string]string{"package.json": "{}", "prisma/schema.prisma": schema, "a.ts": sample.source})
			fix := files.Build(t, "prisma-relation-count-in-list", "a.ts", "findMany", pagedUsers)
			if sample.want == "" {
				if fix != nil {
					t.Errorf("expected manual review only, got %+v", fix)
				}
				return
			}
			if fix == nil || !fix.RequiresReview {
				t.Fatal("expected a review-required edit")
			}
			rewritten := applied(sample.source, fix.Edits)
			if !strings.Contains(rewritten, sample.want) || !strings.Contains(rewritten, "prisma.post.groupBy") || !strings.Contains(rewritten, "postsCountById.get(row.id) ?? 0") {
				t.Errorf("unexpected rewrite: %s", rewritten)
			}
			sourcetest.CheckSyntax(t, "a.ts", sample.source, rewritten)
		})
	}
}

func TestRelationCountRequiresComparableKeys(t *testing.T) {
	const page = "async function page() { return prisma.user.findMany({ take: 5, include: { _count: { select: { posts: true } } } }); }"
	for _, sample := range []struct {
		name, parentKey, childKey string
		want                      bool
	}{
		{"optional parent key", "Int?", "Int?", false},
		{"required parent key and optional child key", "Int", "Int?", true},
		{"ordinary strings", "String", "String?", true},
		{"native text", "String @db.Text", "String? @db.Text", true},
		{"citext parent", "String @db.Citext", "String?", false},
		{"citext child", "String", "String? @postgres.Citext", false},
		{"citext pair", "String @db.Citext", "String? @db.Citext", false},
		{"quoted and commented", `String @default("@db.Citext")`, "String? // @db.Citext", true},
		{"citext after URL", `String @default("https://example.org") @db.Citext`, "String?", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			schema := strings.NewReplacer(
				"  posts Post[]", "  code "+sample.parentKey+" @unique\n  posts Post[]",
				"authorId Int", "authorId "+sample.childKey,
				"author User @relation", "author User? @relation",
				"references: [id]", "references: [code]",
			).Replace(countSchema)
			files := sourcetest.NewProject(t, Builders(), map[string]string{"package.json": "{}", "prisma/schema.prisma": schema, "a.ts": page})
			fix := files.Build(t, "prisma-relation-count-in-list", "a.ts", "findMany", pagedUsers)
			if (fix != nil) != sample.want {
				t.Fatalf("got fix %t, want %t", fix != nil, sample.want)
			}
			if fix != nil && (!fix.RequiresReview || !strings.Contains(applied(page, fix.Edits), "pageRows.map((row) => row.code)")) {
				t.Error("expected a review-required edit grouping by the non-null parent key")
			}
		})
	}
}
