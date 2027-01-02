package checkrun

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestCrossFileServiceQueryIDParity(t *testing.T) {
	for _, location := range []string{"same file", "imported alias"} {
		t.Run(location, func(t *testing.T) {
			checkServiceQueryIDs(t, location == "same file")
		})
	}
}

func checkServiceQueryIDs(t *testing.T, sameFile bool) {
	t.Helper()
	// The separator after the service query advances ECMAScript lines,
	// but leaves the LF-based handler and ID positions unchanged.
	users := `declare const prisma: any;
export async function loadUsers() {
  const rows = await prisma.user.findMany();
  return rows;` + "\u2028" + `
}
export async function direct(req: any, res: any) {
  const rows = await prisma.user.findMany();
  res.json(rows);
}`
	const handler = `
export async function indirect(req: any, res: any) {
  const rows = await readUsers();
  res.json(rows);
}`
	routes := `import { loadUsers as readUsers } from "./users";` + handler
	if sameFile {
		users += "\nconst readUsers = loadUsers;" + handler
		routes = ""
	}
	project := writeProject(t, map[string]string{
		"package.json":  `{"name":"accounts","private":true}`,
		"tsconfig.json": `{"compilerOptions":{"target":"ES2022","module":"commonjs","types":[]}}`,
		"prisma/schema.prisma": `datasource db {
  provider = "sqlite"
}
model User {
  id String @id
  email String @unique
  name String
}`,
		"src/users.ts":  users,
		"src/routes.ts": routes,
	})
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	env := modeEnvironment(t.TempDir())
	getenv := func(name string) string {
		if name == "LOADWISE_INTERNAL_RUN_HIDDEN_RULES" {
			return ""
		}
		return env(name)
	}
	type finding struct {
		File, RuleID, ID, ContextualReason string
		Line                               int
	}
	collect := func(extra ...string) map[int]finding {
		args := append([]string{"check", "--only", "perf", "--json"}, extra...)
		result, err := Run(Options{Cwd: project, Argv: args, PackageRoot: packageRoot, Getenv: getenv})
		if err != nil {
			t.Fatal(err)
		}
		var report struct {
			Performance struct {
				Findings             []finding
				SkippedUnprovenRules bool
			}
		}
		if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
			t.Fatalf("%v: %s", err, result.Stderr)
		}
		if report.Performance.SkippedUnprovenRules != (len(extra) == 0) {
			t.Fatalf("unexpected default pruning for %v: %s", args, result.Stderr)
		}
		queries := map[int]finding{}
		for _, item := range report.Performance.Findings {
			if item.RuleID != "unbounded-list-query" {
				continue
			}
			if item.File != "src/users.ts" || item.ID == "" || queries[item.Line].ID != "" {
				t.Fatalf("unexpected query for %v: %+v", args, item)
			}
			queries[item.Line] = item
		}
		return queries
	}
	const serviceLine, directLine = 3, 7
	full := collect("--all-findings")
	if len(full) != 2 || full[serviceLine].ContextualReason == "" || full[directLine].ID == "" ||
		full[directLine].ContextualReason != "" || full[directLine].ID == full[serviceLine].ID {
		t.Fatalf("expected one contextual service query and one confirmed direct read: %+v", full)
	}
	shown := collect()
	if len(shown) != 1 || shown[directLine] != full[directLine] {
		t.Fatalf("default should preserve the direct query's full-report ID: default=%+v full=%+v", shown, full)
	}
}
