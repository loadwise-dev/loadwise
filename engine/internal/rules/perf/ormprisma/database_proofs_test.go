package ormprisma

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const proofSchema = `datasource db {
  provider = "postgresql"
}
model User {
  id    String @id
  email String @unique
  posts Post[]
  drafts Draft[]
}
model Organization {
  id       String    @id
  settings Setting[]
}
model Post {
  id       String @id
  title    String
  authorId String
  author   User   @relation(fields: [authorId], references: [id], onDelete: Cascade)
}
model Draft {
  id      String  @id
  ownerId String?
  owner   User?   @relation(fields: [ownerId], references: [id], onDelete: Cascade)
}
model Setting {
  id             String       @id
  organizationId String
  organization   Organization @relation(fields: [organizationId], references: [id], onDelete: Cascade)
}
`

const proofSource = `declare const prisma: any;
export async function read(id: string, text: string) {
  await prisma.post.findMany({ where: { authorId: id } });
  await prisma.setting.findMany({ where: { organizationId: id } });
  await prisma.post.findMany({ where: { title: text } });
  await prisma.user.findFirst({ where: { email: { equals: text, mode: 'insensitive' } } });
  await prisma.user.findMany({ where: { email: { contains: text } } });
  await prisma.post.findMany({ where: { title: { contains: text } } });
  const some = (await prisma.post.count({ where: { title: text } })) > 0;
  const one = (await prisma.post.count({ where: { id } })) > 0;
}
`

// confirmedProofs runs both checks over main.ts and returns the proven findings as rule:line.
func confirmedProofs(t *testing.T, files map[string]string, proofOnly bool) []string {
	t.Helper()
	files["package.json"] = `{}`
	project := testprogram.New(t, files)
	source := project.File(t, "main.ts")
	project.Engine.FS = &prisma8FS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	scan := project.Engine.Scan
	if proofOnly {
		scan.ProofOnlyRules = map[string]bool{}
		for ruleID := range evidence.ShownWhenConfirmed {
			scan.ProofOnlyRules[ruleID] = true
		}
	}
	context := rule.NewContext(scan, project.Engine, source, "performance")
	var confirmed []string
	context.Reporter = func(context *rule.Context, report rule.Report) {
		if report.Details != nil && report.Details.String("confidenceReason") == evidence.ShownWhenConfirmed[report.RuleID] {
			line, _ := context.LineAndColumn(context.Start(report.Node))
			confirmed = append(confirmed, report.RuleID+":"+strconv.Itoa(line))
		}
	}
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckPrismaCall(node, context)
			CheckIndexUsage(node, context)
		}
	})
	slices.Sort(confirmed)
	return confirmed
}

func TestDatabaseProofs(t *testing.T) {
	want := []string{
		"index-missing-filter:3", "index-unusable-expression:6", "index-unusable-pattern:7", "prisma-count-for-existence:9",
	}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedProofs(t, map[string]string{"prisma/schema.prisma": proofSchema, "main.ts": proofSource}, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%v: confirmed %v, want %v", proofOnly, got, want)
		}
	}
}

const countSchema = `datasource db {
  provider = "postgresql"
}
model Member {
  id        String    @id
  email     String    @unique
  team      String
  user      String
  deletedAt DateTime?
  name      String
  @@unique([team, user])
}
model Seat {
  team String
  user String
  @@id([team, user])
}
`

func TestCountProofNeedsSeveralPossibleRows(t *testing.T) {
	for _, example := range []struct {
		name, arguments string
		proven          bool
	}{
		{"no filter", ``, true},
		{"plain column", `{ where: { name } }`, true},
		{"half of a compound key", `{ where: { team } }`, true},
		{"a range on the id", `{ where: { id: { gt: name } } }`, true},
		{"several ids", `{ where: { id: { in: [name, team] } } }`, true},
		{"aliased ids inside OR", `{ where: { OR: [{ id: ids }] } }`, true},
		{"shorthand range", `{ where: { id } }`, true},
		{"aliased singleton inside OR", `{ where: { OR: [{ id: only }] } }`, false},
		{"spread ids", `{ where: { id: { in: [...filter] } } }`, true},
		{"one nonunique value", `{ where: { name: { in: [name] } } }`, true},
		{"one excluded id", `{ where: { NOT: { id: { in: [name] } } } }`, true},
		{"spread alternatives", `{ where: { OR: [...filter] } }`, true},
		{"either of two ids", `{ where: { OR: [{ id: name }, { id: team }] } }`, true},
		{"one id", `{ where: { id: { in: [name] } } }`, false},
		{"one alternative", `{ where: { OR: [{ id: name }] } }`, false},
		{"compound unique with one alternative", `{ where: { team, OR: [{ user: { in: [name] } }] } }`, false},
		{"id", `{ where: { id: name } }`, false},
		{"id and tenant", `{ where: { id: name, team } }`, false},
		{"id and soft delete", `{ where: { id: name, deletedAt: null } }`, false},
		{"unique field", `{ where: { email: name } }`, false},
		{"unique field with equals", `{ where: { email: { equals: name, mode: 'insensitive' } } }`, false},
		{"compound unique", `{ where: { team, user: name } }`, false},
		{"id inside AND", `{ where: { name, AND: [{ id: name }] } }`, false},
		{"compound unique across AND", `{ where: { team, AND: { user: name } } }`, false},
		{"filter in a variable", `{ where: filter }`, false},
		{"shorthand filter", `{ where }`, false},
		{"spread", `{ where: { name, ...filter } }`, false},
		{"spread inside AND", `{ where: { AND: [{ ...filter }] } }`, false},
		{"AND in a variable", `{ where: { AND: filter } }`, false},
		{"computed key", `{ where: { [name]: team } }`, false},
	} {
		source := "declare const prisma: any;\nexport async function read(name: string, team: string, filter: any, where: any) {\n" +
			"  const ids = {in: [name, team]}, id = {gt: name}, only = {in: [name]};\n" +
			"  const some = (await prisma.member.count(" + example.arguments + ")) > 0;\n}\n"
		got := confirmedProofs(t, map[string]string{"prisma/schema.prisma": countSchema, "main.ts": source}, false)
		if proven := slices.Contains(got, "prisma-count-for-existence:4"); proven != example.proven {
			t.Errorf("%s: proven=%v, want %v", example.name, proven, example.proven)
		}
	}
	const seat = "declare const prisma: any;\nexport async function read(team: string, user: string) {\n" +
		"  const some = (await prisma.seat.count({ where: { team, user } })) > 0;\n}\n"
	if got := confirmedProofs(t, map[string]string{"prisma/schema.prisma": countSchema, "main.ts": seat}, false); len(got) != 0 {
		t.Errorf("compound id: confirmed %v", got)
	}
}

const searchSchema = `datasource db {
  provider = "postgresql"
}
generator client {
  provider        = "prisma-client-js"
  previewFeatures = ["postgresqlExtensions"]
}
model User {
  id       String @id
  email    String @unique
  tenantId String
  owner    User?  @relation("o", fields: [tenantId], references: [id])
  owned    User[] @relation("o")
  @@index([tenantId])
  EXTRA
}
`

const searchSource = `declare const prisma: any;
export async function read(text: string, tenantId: string) {
  await prisma.user.findMany({ where: { email: { contains: text } } });
  await prisma.user.findMany({ where: { email: { equals: text, mode: 'insensitive' } } });
}
`

func TestServedSearchIsNotProven(t *testing.T) {
	both := []string{"index-unusable-expression:4", "index-unusable-pattern:3"}
	for _, example := range []struct {
		name, schema, migration string
		want                    []string
	}{
		{"plain unique index", "", "", both},
		{"plain index migration", "", `CREATE UNIQUE INDEX "User_email_key" ON "User"("email");`, both},
		{"gin trigram index", "@@index([email(ops: raw(\"gin_trgm_ops\"))], type: Gin)", "", nil},
		{"gist trigram index", "@@index([email(ops: raw(\"gist_trgm_ops\"))], type: Gist)", "", nil},
		{"gin trigram migration", "", `CREATE INDEX by_email ON "User" USING gin ("email" gin_trgm_ops);`, nil},
		{"gist trigram migration", "", `CREATE INDEX by_email ON "User" USING gist ("email" gist_trgm_ops);`, nil},
		{"lower index migration", "", `CREATE INDEX by_email ON "User" (lower("email"));`, nil},
		{"partial index migration", "", `CREATE INDEX by_email ON "User"("email") WHERE "tenantId" IS NULL;`, both},
	} {
		files := map[string]string{"prisma/schema.prisma": strings.Replace(searchSchema, "EXTRA", example.schema, 1), "main.ts": searchSource}
		if example.migration != "" {
			files["prisma/migrations/1_index/migration.sql"] = example.migration
		}
		if got := confirmedProofs(t, files, false); !slices.Equal(got, example.want) {
			t.Errorf("%s: confirmed %v, want %v", example.name, got, example.want)
		}
	}
	citext := strings.Replace(strings.Replace(searchSchema, "EXTRA", "", 1), "email    String @unique", "email    String @unique @db.Citext", 1)
	if got := confirmedProofs(t, map[string]string{"prisma/schema.prisma": citext, "main.ts": searchSource}, false); len(got) != 0 {
		t.Errorf("citext: confirmed %v", got)
	}
}

func TestIndexedCompanionWithdrawsProofs(t *testing.T) {
	const source = `declare const prisma: any;
export async function read(text: string, tenantId: string) {
  await prisma.user.findMany({ where: { tenantId, email: { contains: text } } });
  await prisma.user.findMany({ where: { email: { contains: text }, tenantId: { in: [tenantId] } } });
  await prisma.user.findMany({ where: { AND: [{ tenantId }, { email: { equals: text, mode: 'insensitive' } }] } });
  await prisma.user.findMany({ where: { email: { contains: text }, owner: { id: tenantId } } });
  await prisma.user.findMany({ where: { id: tenantId, email: { contains: text } } });
}
`
	files := map[string]string{"prisma/schema.prisma": strings.Replace(searchSchema, "EXTRA", "", 1), "main.ts": source}
	if got := confirmedProofs(t, files, false); len(got) != 0 {
		t.Errorf("confirmed %v", got)
	}
	// An owned-row filter next to an indexed one is narrowed by that index too.
	const owned = `declare const prisma: any;
export async function read(authorId: string, id: string) {
  await prisma.post.findMany({ where: { authorId, id } });
}
`
	if got := confirmedProofs(t, map[string]string{"prisma/schema.prisma": proofSchema, "main.ts": owned}, false); len(got) != 0 {
		t.Errorf("owned rows: confirmed %v", got)
	}
}

func TestOwnerForeignKeyProof(t *testing.T) {
	project := testprogram.New(t, map[string]string{"prisma/schema.prisma": proofSchema, "package.json": `{}`, "main.ts": ""})
	project.Engine.FS = &prisma8FS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	context := &rule.Context{Scan: project.Engine.Scan, Program: project.Engine}
	proven := map[string]bool{}
	for _, finding := range checkSchemaFile(context, project.Engine.Scan.CurrentDirectory) {
		proven[finding.String("suggestion")] = finding.String("confidenceReason") == evidence.UnindexedOwnerKey
	}
	// Only the required key to the account model counts, not the nullable one or the one to a small parent.
	want := map[string]bool{
		`@@index([authorId], map: "post_author_id_idx")`:                true,
		`@@index([ownerId], map: "draft_owner_id_idx")`:                 false,
		`@@index([organizationId], map: "setting_organization_id_idx")`: false,
	}
	if len(proven) != len(want) {
		t.Fatalf("findings %v", proven)
	}
	for suggestion, expected := range want {
		if proven[suggestion] != expected {
			t.Errorf("%s: proven=%v, want %v (all: %v)", suggestion, proven[suggestion], expected, proven)
		}
	}
}

func TestOwnerForeignKeyAlreadyIndexed(t *testing.T) {
	ownerFindings := func(schemaText, migration string) []string {
		files := map[string]string{"prisma/schema.prisma": schemaText, "package.json": `{}`, "main.ts": ""}
		if migration != "" {
			files["prisma/migrations/1_index/migration.sql"] = migration
		}
		project := testprogram.New(t, files)
		project.Engine.FS = &prisma8FS{project.FS, project.Engine}
		project.Engine.Scan.FS = project.Engine.FS
		context := &rule.Context{Scan: project.Engine.Scan, Program: project.Engine}
		var proven []string
		for _, finding := range checkSchemaFile(context, project.Engine.Scan.CurrentDirectory) {
			if finding.String("confidenceReason") == evidence.UnindexedOwnerKey {
				proven = append(proven, finding.String("suggestion"))
			}
		}
		return proven
	}
	const schemaText = `datasource db {
  provider = "PROVIDER"
}
model User {
  id    String @id
  email String @unique
  posts Post[]
}
model Post {
  id       String @id
  slug     String
  authorId String
  author   User   @relation(fields: [authorId], references: [id], onDelete: Cascade)
  EXTRA
}
`
	postgres := strings.Replace(schemaText, "PROVIDER", "postgresql", 1)
	chain := strings.Replace(postgres, "  EXTRA", "  revisions Revision[]\n  @@index([authorId])", 1) + `model Revision {
  id         String @id
  postId     String
  post       Post @relation(fields: [postId], references: [id], onDelete: Cascade)
  events     Event[]
  @@index([postId])
}
model Event {
  id         String @id
  revisionId String
  revision   Revision @relation(fields: [revisionId], references: [id], onDelete: Cascade)
  EXTRA
}
`
	nullable := strings.Replace(strings.Replace(chain, "postId     String", "postId     String?", 1), "Post @relation", "Post? @relation", 1)
	invitations := strings.NewReplacer("Revision", "Invitation", "revision", "invitation", "  events     Event[]", "  inviteeEmail String @unique\n  events     Event[]").Replace(chain)
	for _, example := range []struct {
		name, schema, extra, migration string
		want                           int
	}{
		{"unindexed", postgres, "", "", 1},
		{"cascade through indexed parents", chain, "", "", 1},
		{"cascade through indexed invitation", invitations, "", "", 1},
		{"invitation alone stays exempt", strings.Replace(invitations, "@@index([postId])", "", 1), "@@index([invitationId])", "", 0},
		{"invitation without account cascade", strings.Replace(invitations, "onDelete: Cascade", "onDelete: Restrict", 1), "", "", 0},
		{"indexed leaf", chain, "@@index([revisionId])", "", 0},
		{"nullable intermediate key", nullable, "", "", 0},
		{"restricted parent", strings.Replace(chain, "onDelete: Cascade", "onDelete: Restrict", 1), "", "", 0},
		{"comment is not a cascade", strings.Replace(chain, ", onDelete: Cascade)", ") // onDelete: Cascade", 1), "", "", 0},
		{"emulated relations", strings.Replace(chain, "datasource db {", "datasource db {\n  relationMode = \"prisma\"", 1), "", "", 0},
		{"account that only created the row", strings.Replace(postgres, ", onDelete: Cascade", "", 1), "", "", 0},
		{"register unique on an address", postgres, "inviteeEmail String @unique", "", 0},
		{"MySQL indexes foreign keys itself", strings.Replace(schemaText, "PROVIDER", "mysql", 1), "", "", 0},
		{"index only in a migration", postgres, "", `CREATE INDEX by_author ON "Post"("authorId");`, 0},
		{"compound index led by the key", postgres, "@@index([authorId, slug])", "", 0},
		{"compound unique led by the key", postgres, "@@unique([authorId, slug])", "", 0},
		{"compound unique migration", postgres, "", `CREATE UNIQUE INDEX by_author ON "Post"("authorId", "slug");`, 0},
	} {
		got := ownerFindings(strings.Replace(example.schema, "EXTRA", example.extra, 1), example.migration)
		if len(got) != example.want {
			t.Errorf("%s: proven %v, want %d", example.name, got, example.want)
		}
	}
}
