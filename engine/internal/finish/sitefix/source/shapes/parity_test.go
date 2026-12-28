package shapes

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestQueueLoopWithPrefixCounter(t *testing.T) {
	text := "async function run(items: string[]) {\n  let count = 0;\n  for (const item of items) {\n    await queue.add('mail', { item });\n    ++count;\n  }\n  return count;\n}\n"
	fix := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text}).
		Build(t, "queue-add-in-loop", "a.ts", "add('mail'", jsv.Member{Key: "collectionKind", Value: "array"})
	if fix == nil || !strings.Contains(applied(text, fix.Edits), "count += jobs.length;") {
		t.Fatalf("fix: %+v", fix)
	}
}

func TestQueueLoopOverPairsWithAnArrayHole(t *testing.T) {
	text := "async function run(entries: [string, string][]) {\n  for (const [, item] of entries) {\n    await queue.add('mail', { item });\n  }\n}\n"
	fix := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text}).
		Build(t, "queue-add-in-loop", "a.ts", "add('mail'", jsv.Member{Key: "collectionKind", Value: "array"})
	if fix == nil || !strings.Contains(applied(text, fix.Edits), "[, item]") {
		t.Fatalf("fix: %+v", fix)
	}
}

func TestTransactionWithAnArrayHoleAndABlankLineInTheCall(t *testing.T) {
	text := "async function run() {\n  await prisma.$transaction(async (tx) => {\n      await fetch(url, {\n   \n        method: 'POST',\n      });\n      const [, second] = await tx.pair();\n      await tx.save(second);\n  });\n}\n"
	want := "async function run() {\n  await fetch(url, {\n\n    method: 'POST',\n  });\n  await prisma.$transaction(async (tx) => {\n      const [, second] = await tx.pair();\n      await tx.save(second);\n  });\n}\n"
	fix := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text}).Build(t, "external-call-in-transaction", "a.ts", "fetch")
	wantText(t, text, fix, want)
}

func TestTransactionInsideAMultilineTemplate(t *testing.T) {
	text := "const page = `\n${render(async () => {\n  await prisma.$transaction(async (tx) => {\n    await fetch(url);\n    await tx.save();\n  });\n})}`;\n"
	want := "const page = `\n${render(async () => {\n  await fetch(url);\n  await prisma.$transaction(async (tx) => {\n    await tx.save();\n  });\n})}`;\n"
	fix := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text}).Build(t, "external-call-in-transaction", "a.ts", "fetch")
	wantText(t, text, fix, want)
}

func TestRedisFixesIgnoreJSDocTypes(t *testing.T) {
	message := jsv.Member{Key: "message", Value: "Use `redis.scanStream(...)`."}
	keys := "async function run() {\n  /** @type {string[]} */\n  const keys = await redis.keys('a:*');\n  return keys;\n}\n"
	typed := strings.Replace(keys, "  /** @type {string[]} */\n", "", 1)
	files := sourcetest.NewProject(t, Builders(), map[string]string{"keys.js": keys, "plain.js": typed})
	withDoc := files.Build(t, "redis-keys-command", "keys.js", "redis.keys", message)
	plain := files.Build(t, "redis-keys-command", "plain.js", "redis.keys", message)
	if withDoc == nil || plain == nil {
		t.Fatalf("fixes: %+v, %+v", withDoc, plain)
	}
	if got, want := applied(keys, withDoc.Edits), applied(typed, plain.Edits); strings.Replace(got, "  /** @type {string[]} */\n", "", 1) != want {
		t.Errorf("got:\n%s\nwant the same fix as without the comment:\n%s", got, want)
	}

	counter := "import Redis from 'ioredis';\nasync function run(redis) {\n  /** @type {number} */\n  const hits = await redis.incr('k');\n  await redis.expire('k', 60);\n  return hits;\n}\n"
	files.Write(t, "counter.js", counter)
	if fix := files.Build(t, "redis-incr-then-expire", "counter.js", "redis.incr"); fix == nil {
		t.Error("a JSDoc type removed the redis-incr-then-expire fix")
	}
}

func TestRedisPairAroundAJSDocTypedef(t *testing.T) {
	text := "async function run() {\n  await redis.incr('k');\n  /** @typedef {string} Name */\n  await redis.expire('k', 60);\n}\n"
	if fix := sourcetest.NewProject(t, Builders(), map[string]string{"a.js": text}).Build(t, "redis-incr-then-expire", "a.js", "redis.incr"); fix != nil {
		t.Errorf("the fix would delete the typedef comment: %+v", fix.Edits)
	}
}

func TestQueueRetryConfigObjectHasNoCatchFix(t *testing.T) {
	text := "async function run() {\n  for (let i = 0; i < 3; i++) {\n    try {\n      return await send();\n    } catch {\n    }\n  }\n}\n"
	files := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text})
	if files.Build(t, "retry-without-backoff", "a.ts", "send") == nil {
		t.Fatal("the loop itself must be fixable")
	}
	config := jsv.Member{Key: "queueRetryConfig", Value: jsv.NewObject()}
	if fix := files.Build(t, "retry-without-backoff", "a.ts", "send", config); fix != nil {
		t.Errorf("fix: %+v", fix)
	}
}

const entityText = "import { Column, Entity, JoinColumn, ManyToOne } from 'typeorm';\n@Entity('commandé') export class Order {\n  @Column()\n  userId: number;\n}\n"

func declared(file string, text string, marker string, message string) jsv.Member {
	offset := strings.Index(text, marker)
	line := strings.Count(text[:offset], "\n") + 1
	column := len([]rune(text[strings.LastIndexByte(text[:offset], '\n')+1:offset])) + 1
	return jsv.Member{Key: "related", Value: []any{jsv.NewObject(
		jsv.Member{Key: "file", Value: file},
		jsv.Member{Key: "line", Value: float64(line)},
		jsv.Member{Key: "column", Value: float64(column)},
		jsv.Member{Key: "message", Value: message},
	)}}
}

func TestTypeormDeclarationAfterNonASCIIText(t *testing.T) {
	fix := sourcetest.NewProject(t, Builders(), map[string]string{"order.ts": entityText}).Build(t, "index-missing-filter", "order.ts", "Order",
		jsv.Member{Key: "suggestion", Value: "@Index('order_user_id_idx', ['userId'])"},
		declared("order.ts", entityText, "Order {", "Entity `Order` is declared here."))
	if fix == nil {
		t.Fatal("no fix was built")
	}
}

const tableText = "import { index, int, mysqlTable } from 'drizzle-orm/mysql-core';\nexport const orders = mysqlTable('orders', { id: int('id'), userId: int('user_id') }, (table) => [\n  index('orders_id_idx').on(table.id),\n]);\n"

func drizzleNote(t *testing.T, files *sourcetest.Project) string {
	t.Helper()
	fix := files.Build(t, "index-missing-filter", "db/schema.ts", "mysqlTable('orders'",
		jsv.Member{Key: "suggestion", Value: "index('orders_user_id_idx').on(table.userId)"},
		declared("db/schema.ts", tableText, "mysqlTable('orders'", "Table `orders` is declared here."))
	if fix == nil {
		t.Fatal("no fix was built")
	}
	return fix.Note
}

func TestDrizzleKitAbsoluteOutFolder(t *testing.T) {
	files := sourcetest.NewProject(t, Builders(), map[string]string{"package.json": "{}", "db/schema.ts": tableText})
	out := filepath.ToSlash(filepath.Join(files.Folder, "generated"))
	files.Write(t, "generated/0001.sql", "")
	files.Write(t, "drizzle.config.ts", "export default { dialect: 'mysql', out: '"+out+"' };")
	if note := drizzleNote(t, files); strings.Contains(note, "no drizzle-kit migrations folder") {
		t.Errorf("the absolute out folder exists, note: %s", note)
	}
}

func TestDrizzleMigrationsFolderIsFoundOncePerRun(t *testing.T) {
	files := sourcetest.NewProject(t, Builders(), map[string]string{"package.json": "{}", "db/schema.ts": tableText, "db/migrations/0001.sql": ""})
	first := drizzleNote(t, files)
	if !strings.Contains(first, "(db/migrations)") {
		t.Fatalf("note: %s", first)
	}
	if err := os.Remove(filepath.Join(files.Folder, "db", "migrations", "0001.sql")); err != nil {
		t.Fatal(err)
	}
	if second := drizzleNote(t, files); second != first {
		t.Errorf("the folder was walked again: %s", second)
	}
	files.Registry = Builders()
	if later := drizzleNote(t, files); later == first {
		t.Error("a new run must walk the project again")
	}
}

func TestPackageRootStopsAtTheTemporaryFolder(t *testing.T) {
	base := t.TempDir()
	temporary := filepath.Join(base, "tmp")
	start := filepath.Join(temporary, "app", "src")
	if err := os.MkdirAll(start, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "package.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	name := "TMPDIR"
	if runtime.GOOS == "windows" {
		name = "TEMP"
	}
	t.Setenv(name, temporary)
	if root := packageRootOf(start); root != start {
		t.Errorf("root %s, want %s: a manifest above the temporary folder claimed the project", root, start)
	}
}

func classProperty(t *testing.T, text string) (*sitefix.File, func(string) string) {
	t.Helper()
	file := sitefix.NewFile("a.ts", filepath.Join(t.TempDir(), "a.ts"), text, nil)
	klass := entityClassAt(file.Source, strings.Index(text, "Order"))
	return file, func(name string) string { return joinColumnName(classPropertyNamed(klass, name)) }
}

func TestJoinColumnNameReadsTheFirstDecorator(t *testing.T) {
	_, nameOf := classProperty(t, "class Order {\n  @ManyToOne() @JoinColumn({ name: 'first' }) @JoinColumn({ name: 'second' })\n  user;\n}\n")
	if name := nameOf("user"); name != "first" {
		t.Errorf("join column %q", name)
	}
}

func TestTypedFileExtensionIsCaseSensitive(t *testing.T) {
	if typedFileRe.Test("A.TS") || !typedFileRe.Test("a.mts") {
		t.Error("the extension test must match only lower-case TypeScript extensions")
	}
}

func TestRedisCounterFixKeepsComments(t *testing.T) {
	plain := "import Redis from 'ioredis';\nasync function run(redis) {\n  await redis.incr('k');\n  await redis.expire('k', 60);\n}\n"
	assigned := strings.Replace(plain, "await redis.incr('k');", "const hits = await redis.incr('k');", 1)
	for _, text := range []string{plain, assigned} {
		commented := strings.Replace(text, "  await redis.expire", "  // one hour\n  await redis.expire", 1)
		files := sourcetest.NewProject(t, Builders(), map[string]string{"plain.js": text, "commented.js": commented})
		if files.Build(t, "redis-incr-then-expire", "plain.js", "redis.incr") == nil {
			t.Error("no fix without a comment")
		}
		if fix := files.Build(t, "redis-incr-then-expire", "commented.js", "redis.incr"); fix != nil {
			t.Errorf("the fix would delete the comment: %+v", fix.Edits)
		}
	}
}
