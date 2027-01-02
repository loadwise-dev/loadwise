package fix

import (
	"io"
	"maps"
	"os/exec"
	"strings"
	"testing"
)

func TestCrossFileServiceQueryFixSelection(t *testing.T) {
	const ruleID = "unbounded-list-query"
	const users = `declare const prisma: any;
export async function loadUsers() {
  const rows = await prisma.user.findMany();
  return rows;
}
export async function direct(req: any, res: any) {
  const rows = await prisma.user.findMany();
  res.json(rows);
}`
	const serviceLine, directLine = 3, 7
	t.Setenv("LOADWISE_INTERNAL_RUN_HIDDEN_RULES", "")
	t.Setenv("LOADWISE_SHOW_UNPROVEN_RULES", "")
	t.Setenv(safeOnlyVariable, "")
	root := project(t, map[string]string{
		"package.json": `{"name":"accounts","private":true}`,
		"prisma/schema.prisma": `datasource db {
  provider = "sqlite"
}
model User {
  id String @id
  email String @unique
  name String
}`,
		"src/users.ts": users,
		"src/routes.ts": `import { loadUsers as readUsers } from "./users";
export async function indirect(req: any, res: any) {
  const rows = await readUsers();
  res.json(rows);
}`,
	})
	session := &Session{Cwd: root, Stdout: io.Discard, Stderr: io.Discard}
	selectIDs := func(extra ...string) (map[int]string, error) {
		t.Helper()
		request, err := parsedCommand(t, root, false, append([]string{"--only", "perf", "--dry-run", "--json", "--no-comments"}, extra...)...)
		if err != nil {
			t.Fatal(err)
		}
		scanned, _, err := session.scanFindings(request)
		if err != nil {
			t.Fatal(err)
		}
		// Inspect rule filtering before bulk review holds back doubtful edits.
		var selection Selection
		if request.ids == nil {
			selection.Findings, err = request.selectedOf(scanned)
		} else {
			selection, err = session.selection(request, scanned)
		}
		if err != nil {
			return nil, err
		}
		found := map[int]string{}
		for _, query := range selection.Findings {
			line, _ := query.Int("line")
			if query.Str("ruleId") != ruleID || query.Str("file") != "src/users.ts" || found[line] != "" {
				t.Fatalf("%v: unexpected selection %s", extra, ids(selection.Findings))
			}
			if selection.ByID {
				edits := changeObjects(query.Object("fix"))
				if len(edits) != 1 || edits[0].Get("line") != float64(line) {
					t.Fatalf("%v: expected one edit on line %d, got %v", extra, line, edits)
				}
			}
			found[line] = query.Str("id")
		}
		return found, nil
	}
	full, err := selectIDs("--rule", ruleID, "--all-findings")
	service, direct := full[serviceLine], full[directLine]
	if err != nil || len(full) != 2 || service == "" || direct == "" || service == direct {
		t.Fatalf("expected distinct service and direct IDs, got %v: %v", full, err)
	}
	check := func(want map[int]string, args ...string) {
		t.Helper()
		if got, err := selectIDs(args...); err != nil || !maps.Equal(got, want) {
			t.Errorf("%v: got %v, want %v: %v", args, got, want, err)
		}
	}
	visible := map[int]string{directLine: direct}
	check(visible, "--rule", ruleID)
	check(visible, "--id", direct)
	// A single hidden ID forces a second scan which must preserve both sites.
	check(full, "--id", direct+","+service)

	if _, err := exec.LookPath("git"); err != nil {
		t.Log("skipping staged checks without git")
		return
	}
	gitIn(t, root, "init", "-q")
	put(t, strings.Replace(users, "findMany();\n  res", "findMany({take: 1});\n  res", 1), root, "src/users.ts")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "base")
	put(t, users, root, "src/users.ts")
	gitIn(t, root, "add", "src/users.ts")
	// The staged scan omits routes.ts, so the service peer need not contribute
	// to the direct query's ID. Replay the ID from that same scope.
	staged, err := selectIDs("--staged", "--rule", ruleID, "--all-findings")
	stagedDirect := staged[directLine]
	if err != nil || len(staged) != 1 || stagedDirect == "" || stagedDirect == service {
		t.Fatalf("expected only the staged direct query, got %v: %v", staged, err)
	}
	check(staged, "--staged", "--id", stagedDirect)
	if _, err := selectIDs("--staged", "--id", stagedDirect+","+service); err == nil || !strings.Contains(err.Error(), "#"+service+" is absent") {
		t.Errorf("staged retry should reject the unchanged service ID, got %v", err)
	}
}
