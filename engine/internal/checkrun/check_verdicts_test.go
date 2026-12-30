package checkrun

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

func testFlavor() nodepath.Flavor {
	if runtime.GOOS == "windows" {
		return nodepath.Win32
	}
	return nodepath.Posix
}

func testStateEnv(base string) func(string) string {
	return func(key string) string {
		if key == "LOCALAPPDATA" || key == "XDG_STATE_HOME" {
			return base
		}
		return ""
	}
}

func makeHistoryStore(t *testing.T, stateBase, root, suffix string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(root))
	dir := filepath.Join(stateBase, "loadwise", "review-history", hex.EncodeToString(sum[:])+suffix)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeReviewFile(t *testing.T, dir, name string, outcomes []reviewOutcome) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"outcomes": outcomes})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func findingObj(ruleID, file string, line float64) *jsv.Object {
	obj := jsv.NewObject()
	obj.Set("ruleId", ruleID)
	obj.Set("file", file)
	obj.Set("line", line)
	return obj
}

func TestVerdictStoreNoStore(t *testing.T) {
	stateBase := t.TempDir()
	project := t.TempDir()
	src := filepath.Join(project, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
	if fn := guard.remembered(project); fn != nil {
		_ = fn(findingObj("r1", "src/index.ts", 1))
	}
	if guard.Announcement() != "" {
		t.Fatal("expected no fallback and no announcement when no store exists")
	}
}

func TestVerdictStoreEmptyHistoryDir(t *testing.T) {
	stateBase := t.TempDir()
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stateBase, "loadwise", "review-history"), 0o700); err != nil {
		t.Fatal(err)
	}
	guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
	if !guard.noStore {
		t.Fatal("expected noStore=true when review-history directory is empty")
	}
	if fn := guard.remembered(project); fn != nil {
		t.Fatal("expected nil remembered callback when review-history directory is empty")
	}
	if guard.Announcement() != "" {
		t.Fatal("expected no fallback and no announcement when no root hash matches")
	}
}

func TestVerdictStoreReplaysVerdictsAcrossSuffixesAndAncestors(t *testing.T) {
	for _, suffix := range []string{"", ".agent", ".reversal"} {
		for _, onAncestor := range []bool{false, true} {
			name := "suffix=" + suffix
			if suffix == "" {
				name = "suffix=default"
			}
			if onAncestor {
				name += "/ancestor"
			} else {
				name += "/dir"
			}
			t.Run(name, func(t *testing.T) {
				stateBase := t.TempDir()
				project := t.TempDir()
				if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				pkg := filepath.Join(project, "packages", "app")
				src := filepath.Join(pkg, "src")
				if err := os.MkdirAll(src, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte("{}"), 0o644); err != nil {
					t.Fatal(err)
				}
				codeLine := "console.log('hello');"
				if err := os.WriteFile(filepath.Join(src, "index.ts"), []byte(codeLine+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				target := pkg
				relFile := "src/index.ts"
				if onAncestor {
					target = project
					relFile = "packages/app/src/index.ts"
				}
				realTarget, _ := realpath(target)
				storeDir := makeHistoryStore(t, stateBase, realTarget, suffix)
				line := 1
				writeReviewFile(t, storeDir, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", []reviewOutcome{
					{
						ID:       "f1",
						Checker:  "perf",
						RuleID:   "no-console",
						RootFile: relFile,
						Line:     &line,
						LineHash: hashVerdictLine("  console.log('hello');  "),
						Status:   "false-positive",
						Evidence: "intentional test log",
					},
				})

				guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
				fn := guard.remembered(pkg)
				if fn == nil {
					t.Fatal("expected remembered callback")
				}
				got := fn(findingObj("no-console", "src/index.ts", 1))
				if got != "Reviewed by an agent: intentional test log" {
					t.Fatalf("unexpected verdict reason: %q", got)
				}
				wantAnnounce := "1 finding hidden by earlier review verdicts (loadwise agent verdicts list)\n"
				if ann := guard.Announcement(); ann != wantAnnounce {
					t.Fatalf("announcement = %q, want %q", ann, wantAnnounce)
				}
				if onAncestor {
					return
				}
				// A repository-wide store appeared after the older package-local receipt was written.
				realRoot, _ := realpath(project)
				ancestor := makeHistoryStore(t, stateBase, realRoot, "")
				replay := func() string {
					lookup := newVerdictGuard(testStateEnv(stateBase), testFlavor()).remembered(pkg)
					return lookup(findingObj("no-console", "src/index.ts", 1))
				}
				if replay() != got {
					t.Error("opening the repository-wide store lost the package verdict")
				}
				writeReviewFile(t, ancestor, "1700000000002-00000000000000000001-00000000-0000-0000-0000-000000000002.review.json", []reviewOutcome{
					{
						ID: "f1", RuleID: "no-console", RootFile: "packages/app/src/index.ts",
						LineHash: hashVerdictLine(codeLine), Status: "verified",
					},
				})
				if replay() != "" {
					t.Error("a newer repository-wide decision did not lift the package verdict")
				}
			})
		}
	}
}

func TestVerdictStoreLaterVerifiedLiftsFalsePositive(t *testing.T) {
	stateBase := t.TempDir()
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "a.ts"), []byte("const x = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	realProject, _ := realpath(project)
	storeDir := makeHistoryStore(t, stateBase, realProject, "")
	lh := hashVerdictLine("const x = 1;")
	line := 1
	writeReviewFile(t, storeDir, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", []reviewOutcome{
		{ID: "f1", Checker: "maint", RuleID: "r1", RootFile: "a.ts", Line: &line, LineHash: lh, Status: "false-positive", Evidence: "old"},
	})
	writeReviewFile(t, storeDir, "1700000000002-00000000000000000001-00000000-0000-0000-0000-000000000002.review.json", []reviewOutcome{
		{ID: "f1", Checker: "maint", RuleID: "r1", RootFile: "a.ts", Line: &line, LineHash: lh, Status: "verified", Evidence: "re-opened"},
	})

	guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
	fn := guard.remembered(project)
	if got := fn(findingObj("r1", "a.ts", 1)); got != "" {
		t.Fatalf("expected verified verdict to lift earlier false-positive, got %q", got)
	}
	if guard.HiddenCount() != 0 {
		t.Fatalf("expected HiddenCount=0, got %d", guard.HiddenCount())
	}
}

func TestVerdictStoreRequiresEvidenceAfterReplacingEarlierVerdict(t *testing.T) {
	project := t.TempDir()
	store := makeHistoryStore(t, t.TempDir(), project, "")
	original := reviewOutcome{
		ID: "finding", Checker: "perf", RuleID: "array-repeated-find", RootFile: "a.ts",
		LineHash: hashVerdictLine("rows.find(match)"), Status: "false-positive", Evidence: "One lookup outside the loop",
	}
	writeReviewFile(t, store, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", []reviewOutcome{original})
	for _, evidence := range []string{"", "  ", "...", "Reviewed!", "n/a"} {
		replacement := original
		replacement.Status, replacement.Evidence = "intentional", evidence
		writeReviewFile(t, store, "1700000000002-00000000000000000001-00000000-0000-0000-0000-000000000002.review.json", []reviewOutcome{replacement})
		if stores := loadVerdictStores([]historyStorage{{root: project, directory: store}}); len(stores) != 0 {
			t.Errorf("a verdict with evidence %q should leave the finding visible", evidence)
		}
	}
}

func TestVerdictStoreReplacesSameIDAfterFunctionRename(t *testing.T) {
	project := t.TempDir()
	store := makeHistoryStore(t, t.TempDir(), project, "")
	original, renamed, sibling := "load", "reload", "other"
	reviewed := reviewOutcome{
		ID: "e6cba8a94d09", Checker: "perf", RuleID: "array-repeated-find", RootFile: "a.ts",
		LineHash: hashVerdictLine("return rows.find(match);"), ContextHash: &original, Status: "false-positive", Evidence: "One lookup per request",
	}
	other := reviewed
	other.ID, other.ContextHash = "cbbf5253faf2", &sibling
	writeReviewFile(t, store, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", []reviewOutcome{reviewed, other})
	reviewed.ContextHash, reviewed.Status = &renamed, "verified"
	writeReviewFile(t, store, "1700000000002-00000000000000000001-00000000-0000-0000-0000-000000000002.review.json", []reviewOutcome{reviewed})
	stores := loadVerdictStores([]historyStorage{{root: project, directory: store}})
	if len(stores) != 1 {
		t.Fatal("expected the unrelated verdict to remain")
	}
	active := stores[0].byFile[reviewed.RuleID+"\x00"+reviewed.RootFile]
	if len(active) != 1 || active[0].ID != other.ID {
		t.Fatalf("only the other declaration should keep its verdict, got %d verdicts", len(active))
	}
}

func TestVerdictStoreMatchesTheReviewedOccurrenceBeforeClaiming(t *testing.T) {
	stateBase, project := t.TempDir(), t.TempDir()
	const source = "const pair = [rows.find(left), rows.find(right)];"
	file := filepath.Join(project, "a.ts")
	if err := os.WriteFile(filepath.Join(project, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	realProject, _ := realpath(project)
	store := makeHistoryStore(t, stateBase, realProject, "")
	firstColumn := strings.Index(source, "rows.find") + 1
	secondColumn := strings.LastIndex(source, "rows.find") + 1
	const firstID = "fc30fc18aea7"
	const secondID = firstID + "-2"
	writeReviewFile(t, store, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", []reviewOutcome{
		{
			ID: secondID, RuleID: "array-repeated-find", RootFile: "a.ts", Column: &secondColumn,
			LineHash: hashVerdictLine(source), Status: "intentional", Evidence: "second call",
		},
	})
	occurrence := func(id string, column int) *jsv.Object {
		finding := findingObj("array-repeated-find", "a.ts", 1)
		finding.Set("id", id)
		finding.Set("column", float64(column))
		return finding
	}
	for _, indent := range []string{"", strings.Repeat(" ", secondColumn-firstColumn)} {
		if err := os.WriteFile(file, []byte(indent+source), 0o644); err != nil {
			t.Fatal(err)
		}
		remembered := newVerdictGuard(testStateEnv(stateBase), testFlavor()).remembered(project)
		if got := remembered(occurrence(firstID, firstColumn+len(indent))); got != "" {
			t.Fatalf("the first occurrence claimed its sibling's verdict: %q", got)
		}
		if got := remembered(occurrence(secondID, secondColumn+len(indent))); got != verdictReasonPrefix+"second call" {
			t.Fatalf("the reviewed occurrence lost its verdict: %q", got)
		}
	}
	writeReviewFile(t, store, "1700000000002-00000000000000000001-00000000-0000-0000-0000-000000000002.review.json", []reviewOutcome{
		{
			ID: firstID, RuleID: "array-repeated-find", RootFile: "a.ts", Column: &firstColumn,
			LineHash: hashVerdictLine(source), Status: "intentional", Evidence: "left",
		},
		{
			ID: secondID, RuleID: "array-repeated-find", RootFile: "a.ts", Column: &secondColumn,
			LineHash: hashVerdictLine(source), Status: "false-positive", Evidence: "right",
		},
	})
	guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
	remembered := guard.remembered(project)
	indent := secondColumn - firstColumn
	if remembered(occurrence(secondID, secondColumn+indent)) != verdictReasonPrefix+"right" ||
		remembered(occurrence(firstID, firstColumn+indent)) != verdictReasonPrefix+"left" || guard.HiddenCount() != 2 {
		t.Fatal("separate decisions on one line must each hide and count their own occurrence")
	}
	writeReviewFile(t, store, "1700000000003-00000000000000000001-00000000-0000-0000-0000-000000000003.review.json", []reviewOutcome{
		{
			ID: firstID, RuleID: "array-repeated-find", RootFile: "a.ts", Column: &firstColumn,
			LineHash: hashVerdictLine(source), Status: "verified",
		},
	})
	remembered = newVerdictGuard(testStateEnv(stateBase), testFlavor()).remembered(project)
	if remembered(occurrence(firstID, firstColumn+indent)) != "" ||
		remembered(occurrence(secondID, secondColumn+indent)) != verdictReasonPrefix+"right" {
		t.Fatal("updating the first call changed the second verdict")
	}
}

func TestVerdictStorePartialStatementUpdate(t *testing.T) {
	var index orderedVerdicts
	const context = "shared statement"
	left := reviewOutcome{ID: "e6cba8a94d09", LineHash: "left", Status: "intentional", receipt: "first"}
	right := reviewOutcome{ID: "cbbf5253faf2", LineHash: "right", Status: "false-positive", receipt: "first"}
	index.set(context, &left)
	index.set(context, &right)
	update := left
	update.Status = "verified"
	update.receipt = "second"
	index.set(context, &update)
	group := index.latest[context]
	if len(group) != 2 || !slices.Contains(group, &right) || !slices.Contains(group, &update) {
		t.Fatalf("reviewing the left call erased its sibling: %v", group)
	}
}

func TestVerdictStoreRewrappedOccurrences(t *testing.T) {
	stateBase, project := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	realProject, _ := realpath(project)
	store := makeHistoryStore(t, stateBase, realProject, "")
	file := filepath.Join(project, "a.ts")
	writeBody := func(body string) {
		if err := os.WriteFile(file, []byte("function load() {\n"+body+"\n}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const original = "  return [rows.find(left), rows.find(right)];"
	writeBody(original)
	column := strings.LastIndex(original, "rows.find") + 1
	context := contextHashOf(file, 2, column, true)
	if context == "" {
		t.Fatal("missing original context")
	}
	writeReviewFile(t, store, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", []reviewOutcome{
		{
			ID: "fc30fc18aea7-2", RuleID: "array-repeated-find", RootFile: "a.ts", Column: &column,
			LineHash: hashVerdictLine(original), ContextHash: &context, Status: "intentional", Evidence: "second",
		},
	})
	occurrence := func(id string, line, column int) *jsv.Object {
		finding := findingObj("array-repeated-find", "a.ts", float64(line))
		finding.Set("id", id)
		finding.Set("column", float64(column))
		return finding
	}
	const pair = "    rows.find(left), rows.find(right)"
	writeBody("  return [\n" + pair + "\n  ];")
	first := occurrence("48a372c0e32a", 3, 5)
	second := occurrence("48a372c0e32a-2", 3, strings.LastIndex(pair, "rows.find")+1)
	for _, order := range [][]*jsv.Object{{first, second}, {second, first}} {
		remembered := newVerdictGuard(testStateEnv(stateBase), testFlavor()).remembered(project, order...)
		for _, item := range order {
			if got := remembered(item); (got == verdictReasonPrefix+"second") != (item == second) {
				t.Errorf("wrong call claimed the verdict for %s: %q", item.Str("id"), got)
			}
		}
	}
	writeBody("  return [\n    rows.find(left),\n    rows.find(right)\n  ];")
	first = occurrence("e6cba8a94d09", 3, 5)
	second = occurrence("cbbf5253faf2", 4, 5)
	for _, id := range []string{"fc30fc18aea7-2", "fc30fc18aea7"} {
		writeReviewFile(t, store, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", []reviewOutcome{
			{
				ID: id, RuleID: "array-repeated-find", RootFile: "a.ts", LineHash: hashVerdictLine(original),
				ContextHash: &context, Status: "intentional", Evidence: "one call",
			},
		})
		for _, order := range [][]*jsv.Object{{first, second}, {second, first}} {
			remembered := newVerdictGuard(testStateEnv(stateBase), testFlavor()).remembered(project, order...)
			if remembered(order[0]) != "" || remembered(order[1]) != "" {
				t.Errorf("an ambiguous split call claimed %s", id)
			}
		}
	}
}

func TestVerdictStoreContextHashFallback(t *testing.T) {
	stateBase := t.TempDir()
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(project, "a.ts")
	original := "function f(a: number, b: number) {\n  return a + b;\n}\n"
	if err := os.WriteFile(file, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	realFile, _ := realpath(file)
	ctx := contextHashOf(realFile, 2, 10, true)
	if ctx == "" {
		t.Fatal("expected non-empty contextHash for TS statement")
	}
	// Reformat the line (trailing semicolon removed): lineHash changes, contextHash stays identical.
	reformatted := "function f(a: number, b: number) {\n  return a + b\n}\n"
	if err := os.WriteFile(file, []byte(reformatted), 0o644); err != nil {
		t.Fatal(err)
	}
	realProject, _ := realpath(project)
	storeDir := makeHistoryStore(t, stateBase, realProject, "")
	line := 2
	writeReviewFile(t, storeDir, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", []reviewOutcome{
		{
			ID:          "f1",
			Checker:     "perf",
			RuleID:      "r1",
			RootFile:    "a.ts",
			Line:        &line,
			LineHash:    hashVerdictLine("return a + b;"),
			ContextHash: &ctx,
			Status:      "intentional",
			Evidence:    "reformatted line",
		},
	})
	guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
	fn := guard.remembered(project)
	f := findingObj("r1", "a.ts", 2)
	f.Set("column", float64(10))
	if got := fn(f); got != "Reviewed by an agent: reformatted line" {
		t.Fatalf("expected contextHash fallback match, got %q", got)
	}

	// Removing a declaration may leave a previously duplicated line unique at its old coordinates.
	if err := os.WriteFile(file, []byte(strings.Replace(original, "function f", "function g", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	f.Set("id", "other-declaration")
	if got := newVerdictGuard(testStateEnv(stateBase), testFlavor()).remembered(project)(f); got != "" {
		t.Fatalf("verdict transferred to a different declaration: %q", got)
	}
	if err := os.WriteFile(file, []byte(reformatted), 0o644); err != nil {
		t.Fatal(err)
	}

	// An explicit re-review of the reformatted line must also retire the original line fingerprint.
	writeReviewFile(t, storeDir, "1700000000002-00000000000000000001-00000000-0000-0000-0000-000000000002.review.json", []reviewOutcome{
		{
			ID:          "reformatted",
			Checker:     "perf",
			RuleID:      "r1",
			RootFile:    "a.ts",
			Line:        &line,
			LineHash:    hashVerdictLine("return a + b"),
			ContextHash: &ctx,
			Status:      "verified",
		},
	})
	if got := newVerdictGuard(testStateEnv(stateBase), testFlavor()).remembered(project)(f); got != "" {
		t.Fatalf("expected re-review to lift the verdict, got %q", got)
	}
}

func TestVerdictHistoryThatCannotBeTrustedHidesNothing(t *testing.T) {
	const falsePositive = `{"outcomes":[{"ruleId":"r1","rootFile":"a.ts","lineHash":"%s","status":"false-positive","evidence":"e"}]}`
	receiptName := func(order string) string {
		return "170000000000" + order + "-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json"
	}
	for name, damage := range map[string]func(t *testing.T, store string){
		"a record that is not JSON": func(t *testing.T, store string) {
			if err := os.WriteFile(filepath.Join(store, receiptName("2")), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"a record with a second name": func(t *testing.T, store string) {
			if err := os.Link(filepath.Join(store, receiptName("1")), filepath.Join(store, receiptName("2"))); err != nil {
				t.Skip(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			stateBase, project := t.TempDir(), t.TempDir()
			for file, text := range map[string]string{"package.json": "{}", "a.ts": "const x = 1;\n"} {
				if err := os.WriteFile(filepath.Join(project, file), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			realProject, _ := realpath(project)
			store := makeHistoryStore(t, stateBase, realProject, "")
			record := fmt.Sprintf(falsePositive, hashVerdictLine("const x = 1;"))
			if err := os.WriteFile(filepath.Join(store, receiptName("1")), []byte(record), 0o600); err != nil {
				t.Fatal(err)
			}
			hidden := func() string {
				return newVerdictGuard(testStateEnv(stateBase), testFlavor()).remembered(project)(findingObj("r1", "a.ts", 1))
			}
			if hidden() == "" {
				t.Fatal("expected the intact history to hide the finding")
			}
			damage(t, store)
			if reason := hidden(); reason != "" {
				t.Fatalf("expected the finding to stay visible, got %q", reason)
			}
		})
	}
}

func TestVerdictGuardCachesAncestorsAndNonMatchingStores(t *testing.T) {
	stateBase := t.TempDir()
	project := t.TempDir()
	makeHistoryStore(t, stateBase, filepath.Join(project, "other-repo"), "")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	nestedA := filepath.Join(project, "packages", "a", "src", "nested")
	nestedB := filepath.Join(project, "packages", "b", "src")
	for _, dir := range []string{nestedA, nestedB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
	if guard.noStore {
		t.Fatal("expected noStore=false when review-history contains an unrelated store")
	}
	if len(guard.storeDirs) != 1 {
		t.Fatalf("expected 1 cached storeDir, got %d", len(guard.storeDirs))
	}
	fn1 := guard.remembered(project)
	fn2 := guard.remembered(project)
	if got := fn1(findingObj("r1", "packages/a/src/nested/x.ts", 1)); got != "" {
		t.Fatalf("expected empty verdict, got %q", got)
	}
	if got := fn2(findingObj("r2", "packages/a/src/nested/y.ts", 1)); got != "" {
		t.Fatalf("expected empty verdict, got %q", got)
	}
	if got := fn2(findingObj("r3", "packages/b/src/z.ts", 1)); got != "" {
		t.Fatalf("expected empty verdict, got %q", got)
	}
	realProject, _ := realpath(project)
	if got := guard.findProjectRoot(nestedA); got != realProject && got != guard.flavor.Resolve(project) {
		t.Fatalf("unexpected project root for nestedA: %q (want %q)", got, project)
	}
	if _, ok := guard.markerRootByDir[guard.flavor.Resolve(filepath.Join(project, "packages", "a"))]; !ok {
		t.Fatal("expected ancestor directory packages/a to be memoized in markerRootByDir")
	}
	if _, ok := guard.storesByProject[guard.flavor.Resolve(project)]; !ok {
		t.Fatal("expected project store lookup to be shared in storesByProject")
	}
}

func TestProjectRootOfFoldersWithOnlyACompilerConfig(t *testing.T) {
	boundary := t.TempDir()
	app := filepath.Join(boundary, "app")
	deep := filepath.Join(app, "src", "deep")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "tsconfig.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	guard := newVerdictGuard(testStateEnv(t.TempDir()), testFlavor())
	guard.temporaryDirectory = boundary

	app = guard.flavor.Resolve(app)
	if got := guard.findProjectRoot(deep); got != app {
		t.Errorf("project of %q = %q, want %q", deep, got, app)
	}
	for _, folder := range []string{deep, filepath.Dir(deep), app} {
		if got := guard.exactProjectByDir[guard.flavor.Resolve(folder)]; got != app {
			t.Errorf("cached project of %q = %q, want %q", folder, got, app)
		}
	}
}

func TestMovedVerdictNeedsTheSameContextAndAGoneLine(t *testing.T) {
	context := "context"
	outcome := &reviewOutcome{LineHash: "line", ContextHash: &context}
	always := func(*reviewOutcome) bool { return true }
	candidates := []*reviewOutcome{outcome}
	readContext := func() string { return context }

	if got := movedVerdict(candidates, map[string]int{}, readContext, "", always); got != outcome {
		t.Errorf("a gone line with the same context gave %v", got)
	}
	shouldNotParse := func() string {
		t.Fatal("parsed a source when the original verdict line is still present")
		return ""
	}
	if got := movedVerdict(candidates, map[string]int{"line": 1}, shouldNotParse, "", always); got != nil {
		t.Errorf("a line still in the file gave %v", got)
	}
	if got := movedVerdict(candidates, map[string]int{}, func() string { return "other" }, "", always); got != nil {
		t.Errorf("another context gave %v", got)
	}
}
