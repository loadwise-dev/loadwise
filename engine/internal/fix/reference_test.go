package fix

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// testdata/reference-cases.json holds calls the tests of the former TypeScript command made, one per line, with the
// files before and after and what the command answered. {root} stands for the project folder.

const rootMark = "{root}"

var markedPath = regexp.MustCompile("\\{root\\}[^\\s\"'`]*")

// withRootMark names the project folder {root}, with forward slashes in every path below it.
func withRootMark(root, text string) string {
	for _, spelling := range []string{root, strings.ToLower(root[:1]) + root[1:], filepath.ToSlash(root)} {
		text = strings.ReplaceAll(text, spelling, rootMark)
	}
	return markedPath.ReplaceAllStringFunc(text, func(path string) string { return strings.ReplaceAll(path, `\`, "/") })
}

func referenceCases(t *testing.T) []*jsv.Object {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join("testdata", "reference-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jsv.Parse(string(contents))
	if err != nil {
		t.Fatal(err)
	}
	var cases []*jsv.Object
	for _, item := range parsed.([]any) {
		cases = append(cases, item.(*jsv.Object))
	}
	return cases
}

// inFolder is the case with {root} replaced by a folder that holds its files.
func inFolder(t *testing.T, sample *jsv.Object) (*jsv.Object, string) {
	t.Helper()
	root := realFolder(t)
	placed, err := jsv.Parse(strings.ReplaceAll(jsv.MustStringify(sample, 0), rootMark, filepath.ToSlash(root)))
	if err != nil {
		t.Fatal(err)
	}
	object := placed.(*jsv.Object)
	files := object.Object("files")
	for _, name := range files.Keys() {
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		put(t, files.Str(name), root, filepath.FromSlash(name))
	}
	return object, root
}

// checkFiles compares the folder with the files of the case, some of which the call changed.
func checkFiles(t *testing.T, sample *jsv.Object, root string) {
	t.Helper()
	expected := map[string]string{}
	for _, group := range []string{"files", "after"} {
		files := sample.Object(group)
		for _, name := range files.Keys() {
			if !strings.HasSuffix(name, "/") {
				expected[name] = files.Str(name)
			}
		}
	}
	for name, text := range expected {
		if found := withRootMark(root, textOf(t, root, name)); found != text {
			t.Errorf("%s: %q, expected %q", name, found, text)
		}
	}
	_ = filepath.WalkDir(root, func(file string, entry os.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		name, _ := filepath.Rel(root, file)
		if _, known := expected[filepath.ToSlash(name)]; !known && !entry.IsDir() {
			t.Errorf("left behind: %s", name)
		}
		return nil
	})
}

func objectsOf(values []any) []*jsv.Object {
	found := make([]*jsv.Object, len(values))
	for index, value := range values {
		found[index], _ = value.(*jsv.Object)
	}
	return found
}

func printedChanges(changes []any) string {
	var lines []string
	for _, item := range changes {
		change := item.(*jsv.Object)
		line, _ := change.Number("line")
		lines = append(lines, fmt.Sprintf("%s:%v %q -> %q", strings.ReplaceAll(change.Str("file"), `\`, "/"), line, change.Str("before"), change.Str("after")))
	}
	return strings.Join(lines, "; ")
}

// bulkAnswer applies the findings as `loadwise fix` does and describes the result.
func bulkAnswer(t *testing.T, sample *jsv.Object, root string) (answer string) {
	t.Helper()
	list, _ := sample.Array("findings")
	findings := objectsOf(list)
	options := sample.Object("options")
	on := func(name string) bool { value, _ := options.Bool(name); return value }
	selection := Selection{Findings: findings, ByID: on("selectedById")}
	if reservations, given := sample.Array("reservations"); given {
		selection.Reservations = []*jsv.Object{}
		for _, item := range reservations {
			if index, shared := item.(float64); shared {
				selection.Reservations = append(selection.Reservations, findings[int(index)])
			} else {
				selection.Reservations = append(selection.Reservations, item.(*jsv.Object))
			}
		}
	}
	classified, err := Classify(root, selection)
	if err != nil {
		return "error " + err.Error()
	}
	if on("requireAll") && len(classified.OutsideScope) > 0 {
		return "error " + classified.outsideReasons()
	}
	approval := ApprovedAutomatic
	if on("includeReview") {
		approval = ApprovedReview
		if selection.ByID {
			approval = ApprovedEach
		}
	}
	approved, pending := classified.Approved(approval)
	written, err := Apply(approved, Options{Directory: root, DryRun: on("dryRun"), Approval: approval,
		VerifyTypes: options.Get("verifyTypes") != false, RequireAll: on("requireAll")})
	if err != nil {
		return "error " + err.Error()
	}
	var lines []string
	for _, finding := range written.Applied {
		changes, _ := finding.Object("fix").Array("changes")
		lines = append(lines, "applied "+finding.Str("id")+" "+printedChanges(changes))
	}
	for _, refused := range slices.Concat(classified.OutsideScope, written.Refused) {
		lines = append(lines, "refused "+refused.Finding.Str("id")+" "+refused.Reason)
	}
	return strings.Join(append(lines, "pending "+ids(pending), fmt.Sprintf("files %d", len(written.Updates))), "\n")
}

func bulkExpected(outcome *jsv.Object) string {
	if thrown, failed := outcome.String("thrown"); failed {
		return "error " + thrown
	}
	value := outcome.Object("value")
	var lines []string
	applied, _ := value.Array("applied")
	for _, item := range objectsOf(applied) {
		changes, _ := item.Array("changes")
		lines = append(lines, "applied "+item.Str("id")+" "+printedChanges(changes))
	}
	refused, _ := value.Array("refused")
	for _, item := range objectsOf(refused) {
		lines = append(lines, "refused "+item.Str("id")+" "+item.Str("reason"))
	}
	pending, _ := value.Array("pending")
	changed, _ := value.Number("changedFiles")
	return strings.Join(append(lines, "pending "+strings.Join(texts(pending), ","), fmt.Sprintf("files %v", changed)), "\n")
}

func typeAnswer(t *testing.T, sample *jsv.Object, root string) string {
	t.Helper()
	r, err := newRun(root)
	if err != nil {
		t.Fatal(err)
	}
	originals, candidates := jskit.NewMap[string, *string](), jskit.NewMap[string, string]()
	entries := func(group string, add func(file string, text *string)) {
		list, _ := sample.Array(group)
		for _, entry := range objectsOf(list) {
			text, given := entry.String("text")
			file := filepath.FromSlash(entry.Str("file"))
			if given {
				add(file, &text)
			} else {
				add(file, nil)
			}
		}
	}
	entries("originals", originals.Set)
	entries("updates", func(file string, text *string) { candidates.Set(file, *text) })
	found, err := r.newTypeErrors(originals, candidates)
	if err != nil {
		return "error " + err.Error()
	}
	var lines []string
	found.Each(func(file, reason string) { lines = append(lines, "error in "+file+" "+reason) })
	for file, reason := range r.unchecked {
		lines = append(lines, "unchecked "+file+" "+reason)
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

func typeExpected(outcome *jsv.Object, listsUnchecked bool) string {
	var lines []string
	add := func(prefix string, reasons *jsv.Object) {
		for _, file := range reasons.Keys() {
			reason := strings.TrimPrefix(reasons.Str(file), file+": the fix would introduce a type error (")
			lines = append(lines, prefix+file+" "+strings.TrimSuffix(reason, "), so it was not applied"))
		}
	}
	add("error in ", outcome.Object("value"))
	if listsUnchecked {
		add("unchecked ", outcome.Object("unchecked"))
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

func checkerAnswer(t *testing.T, sample *jsv.Object, root string) string {
	t.Helper()
	options := sample.Object("options")
	on := func(name string) bool { value, _ := options.Bool(name); return value }
	given := jsv.NewObject(jsv.Member{Key: "json", Value: on("json")}, jsv.Member{Key: "yes", Value: on("all")},
		jsv.Member{Key: "no-format", Value: options.Get("format") == false}, jsv.Member{Key: "no-comments", Value: options.Get("comments") == false})
	if named, chosen := sample.Array("ids"); chosen {
		given.Set("only", named)
	}
	checker := sample.Str("checker")
	if checker != maintCommand {
		checker = "perf"
	}
	list, _ := sample.Array("findings")
	written := strings.TrimSuffix(strings.TrimPrefix(jsv.MustStringify(given, 0), "{"), "}")
	code, stdout, err := checkerCase{checker: checker, options: written}.run(t, root, objectsOf(list)...)
	if err != nil {
		return "error " + err.Error()
	}
	return fmt.Sprintf("exit %d\n%s", code, stdout)
}

func checkerExpected(outcome *jsv.Object) string {
	if thrown, failed := outcome.String("thrown"); failed {
		return "error " + thrown
	}
	code, _ := outcome.Number("value")
	printed, _ := outcome.Array("printed")
	text := ""
	for _, line := range texts(printed) {
		text += line + "\n"
	}
	return fmt.Sprintf("exit %v\n%s", code, text)
}

func TestReferenceCases(t *testing.T) {
	for _, recorded := range referenceCases(t) {
		t.Run(recorded.Str("name"), func(t *testing.T) {
			if onWindows, _ := recorded.Bool("windows"); onWindows && runtime.GOOS != "windows" {
				t.Skip("about Windows file names")
			}
			sample, root := inFolder(t, recorded)
			outcome := recorded.Object("outcome")
			var answer, expected string
			switch recorded.Str("call") {
			case "applyBulkFixes":
				answer, expected = bulkAnswer(t, sample, root), bulkExpected(outcome)
			case "introducedTypeErrors":
				unchecked := outcome.Object("unchecked")
				answer, expected = typeAnswer(t, sample, root), typeExpected(outcome, unchecked != nil)
				if unchecked == nil {
					answer = strings.Join(slices.DeleteFunc(strings.Split(answer, "\n"), func(line string) bool { return strings.HasPrefix(line, "unchecked ") }), "\n")
				}
			default:
				answer, expected = checkerAnswer(t, sample, root), checkerExpected(outcome)
			}
			if found := withRootMark(root, answer); found != expected {
				t.Errorf("answered\n%s\nexpected\n%s", found, expected)
			}
			checkFiles(t, recorded, root)
		})
	}
}
