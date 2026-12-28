package checkrun

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

const insertedIDHelper = "src/database/read-inserted-id.ts"

func insertedIDFiles(extra map[string]string) map[string]string {
	files := map[string]string{
		"node_modules/drizzle-orm/index.d.ts": "export type SQL = object;\nexport function sql(parts: TemplateStringsArray): SQL;",
		"node_modules/drizzle-orm/mysql2/index.d.ts": "export class MySql2Database {\n" +
			"    insert(table: object): { values(row: object): Promise<[{ insertId: number }]> };\n" +
			"    execute(query: object): Promise<unknown[]>;\n  }",
		"node_modules/drizzle-orm/mysql-core/index.d.ts": "export function mysqlTable(name: string, columns: object): object;\n" +
			"    export function int(name: string): {autoincrement(): object};",
		"src/database/schema.ts": "export {};",
	}
	maps.Copy(files, extra)
	return files
}

func insertedIDService(table string) string {
	return strings.ReplaceAll(`import { sql } from 'drizzle-orm';
import { mysqlTable, int } from 'drizzle-orm/mysql-core';
import { MySql2Database } from 'drizzle-orm/mysql2';
const TABLE = mysqlTable('TABLE', {id: int('id').autoincrement()});
declare const transaction: MySql2Database;
export async function create() {
  await transaction.insert(TABLE).values({ name: 'a' });
  const lastIdResult = await transaction.execute(sql`+"`SELECT LAST_INSERT_ID() as id`"+`);
  const insertedId = (lastIdResult[0] as unknown as Array<{ id: number }>)[0]!.id;
  return insertedId;
}
`, "TABLE", table)
}

func createdHelpers(finding previewedFinding) []previewChange {
	var created []previewChange
	for _, change := range finding.Fix.Changes {
		if change.Create {
			created = append(created, change)
		}
	}
	return created
}

func insertedIDFindings(t *testing.T, files map[string]string) []previewedFinding {
	t.Helper()
	findings := previewedFindings(t, "drizzle-last-insert-id", files)
	for _, finding := range findings {
		if finding.Fix == nil {
			t.Fatalf("no fix: %+v", finding)
		}
	}
	return findings
}

func TestInsertedIDFixSharesOneHelperNextToTheDatabaseCode(t *testing.T) {
	findings := insertedIDFindings(t, insertedIDFiles(map[string]string{
		"src/orders/orders.service.ts": insertedIDService("orders"),
		"src/carts/carts.service.ts":   insertedIDService("carts"),
	}))
	if len(findings) != 2 {
		t.Fatalf("%+v", findings)
	}
	var helper string
	for _, finding := range findings {
		created := createdHelpers(finding)
		if !finding.Fix.RequiresReview || len(created) != 1 || !strings.HasSuffix(filepath.ToSlash(created[0].File), insertedIDHelper) {
			t.Fatalf("created %+v", created)
		}
		if helper != "" && helper != created[0].After {
			t.Errorf("the two sites write different helpers:\n%s\n%s", helper, created[0].After)
		}
		helper = created[0].After
		after := afterTexts(finding)
		for _, want := range []string{"import { readInsertedId } from '../database/read-inserted-id';", "const insertedId = await readInsertedId(lastIdResult, transaction);"} {
			if !strings.Contains(after, want) {
				t.Errorf("%q is missing:\n%s", want, after)
			}
		}
	}
	if !strings.Contains(helper, "export async function readInsertedId(") || !strings.Contains(helper, "LAST_INSERT_ID()") {
		t.Errorf("helper:\n%s", helper)
	}
}

func TestInsertedIDFixReusesAnExistingHelper(t *testing.T) {
	findings := insertedIDFindings(t, insertedIDFiles(map[string]string{
		insertedIDHelper:               "export async function readInsertedId(result: unknown, database: unknown) { return 1; }\n",
		"src/orders/orders.service.ts": insertedIDService("orders"),
	}))
	if len(findings) != 1 || len(createdHelpers(findings[0])) != 0 ||
		!strings.Contains(afterTexts(findings[0]), "from '../database/read-inserted-id'") {
		t.Errorf("%+v", findings)
	}
}

func TestInsertedIDHelperImportFollowsTheExtensionStyle(t *testing.T) {
	service := insertedIDService("orders")
	withSchemaType := strings.Replace(service, "import { sql } from 'drizzle-orm';",
		"import { sql } from 'drizzle-orm';\nimport type {} from '../database/schema.js';", 1)
	cases := []struct {
		name, service, tsconfig string
		extension               bool
	}{
		{"file writes extensions", withSchemaType, "", true},
		{"relative re-export", service + "export * from '../database/schema.js';\n", "", true},
		{"NodeNext tsconfig", service, "{\n  // Node ESM resolution\n  \"compilerOptions\": { \"module\": \"NodeNext\" }\n}\n", true},
		{"bundler tsconfig", service, `{ "compilerOptions": { "module": "ESNext", "moduleResolution": "Bundler" } }`, false},
	}
	for _, test := range cases {
		files := insertedIDFiles(map[string]string{"src/orders/orders.service.ts": test.service})
		if test.tsconfig == "" {
			test.tsconfig = `{ "compilerOptions": { "module": "ESNext", "moduleResolution": "Bundler" } }`
		}
		files["tsconfig.json"] = test.tsconfig
		findings := insertedIDFindings(t, files)
		if len(findings) == 0 || strings.Contains(afterTexts(findings[0]), "read-inserted-id.js") != test.extension {
			t.Errorf("%s: %+v", test.name, findings)
		}
	}
}

func TestInsertedIDFixStaysInlineWithoutDatabaseCode(t *testing.T) {
	cases := []struct{ name, service, want string }{
		{"plain", insertedIDService("orders"), "LAST_INSERT_ID"},
		{"comment holding equals", strings.Replace(insertedIDService("orders"), "insertedId = ", "insertedId = /* id = key */ ", 1),
			"insertedId = /* id = key */\nlastIdResult?.[0]?.insertId"},
	}
	for _, test := range cases {
		files := insertedIDFiles(map[string]string{"src/orders/orders.service.ts": test.service})
		delete(files, "src/database/schema.ts")
		findings := insertedIDFindings(t, files)
		if len(findings) != 1 || len(createdHelpers(findings[0])) != 0 || !strings.Contains(afterTexts(findings[0]), test.want) {
			t.Errorf("%s: %s", test.name, afterTexts(findings[0]))
		}
	}
}
