package polyglotcli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
)

type scanCase struct {
	Name string `json:"name"`
	// Kind is the pillar, or raw-<pillar> for a scan whose matches are reported as the rules made them.
	Kind  string   `json:"kind"`
	Paths []string `json:"paths"`
	Files map[string]struct {
		Text   string `json:"text"`
		Base64 string `json:"base64"`
	} `json:"files"`
	Directories []string    `json:"directories"`
	Want        scanOutcome `json:"want"`
}

type scanFinding struct {
	File             string `json:"file"`
	Line             int    `json:"line"`
	Column           int    `json:"column"`
	RuleID           string `json:"ruleId"`
	Message          string `json:"message"`
	ContextualReason string `json:"contextualReason"`
}

type scanOutcome struct {
	Error    string        `json:"error"`
	Scanned  int           `json:"scanned"`
	Findings []scanFinding `json:"findings"`
	// Skipped is "file: reason" of each skipped file, sorted.
	Skipped []string `json:"skipped"`
}

// scanProject runs one scan of the project as `loadwise <pillar> polyglot` does, before the config and the report.
func scanProject(directory, kind string, paths []string, ignored func(string, bool) bool) scanOutcome {
	pillar, raw := strings.CutPrefix(kind, "raw-")
	env, _ := checkrun.CommandEnv(directory, func(string) string { return "" })
	request := ScanRequest{
		Env:         env,
		PackageRoot: packageRoot,
		Config:      filepath.Join(packageRoot, "polyglot", pillar, "sgconfig.yml"),
		IsIgnored:   ignored,
		Note:        func(string) {},
	}
	for _, path := range paths {
		request.Paths = append(request.Paths, filepath.Join(directory, filepath.FromSlash(path)))
	}
	switch pillar {
	case Performance:
		request.Extensions = performanceExtensions
	case Reliability:
		request.Extensions = reliabilityExtensions
	}
	scan, err := Run(context.Background(), request)
	if err != nil {
		return scanOutcome{Error: strings.ReplaceAll(filepath.ToSlash(err.Error()), filepath.ToSlash(directory), "<root>")}
	}
	if pillar == Security && !raw {
		scan.Findings = readDesModes(scan.Findings)
	}
	outcome := scanOutcome{Scanned: scan.ScannedFiles, Findings: []scanFinding{}, Skipped: []string{}}
	for _, finding := range scan.Findings {
		outcome.Findings = append(outcome.Findings, scanFinding(finding))
	}
	for _, skipped := range scan.SkippedFiles {
		outcome.Skipped = append(outcome.Skipped, skipped.File+": "+skipped.Reason)
	}
	slices.Sort(outcome.Skipped)
	return outcome
}

func TestNamespacedRubyModelIsVisibleOnlyWithinItsRailsApp(t *testing.T) {
	requireAstGrep(t)
	const controller = "app/controllers/orders.rb"
	const lookup = "ids.map { |id| Billing::Order.find(id) }\n"
	directory := project(t, map[string]string{
		"app/models/billing/order.rb":  "class Billing::Order < ApplicationRecord; end\n",
		"app/models/billing/legacy.rb": "class Legacy < ApplicationRecord; end\n",
		controller: lookup +
			"ids.map { |id| Shipping::Order.find(id) }\n" +
			"ids.map { |id| Order.find(id) }\n" +
			"ids.map { |id| Legacy.find(id) }\n",
		"other/" + controller:             lookup,
		"app/engines/store/" + controller: lookup,
	})
	got := scanProject(directory, Performance, []string{"."}, nil)
	if got.Error != "" || got.Scanned != 5 || len(got.Skipped) != 0 || len(got.Findings) != 1 ||
		got.Findings[0].File != controller || got.Findings[0].Line != 1 || got.Findings[0].RuleID != rubyLookupRule {
		t.Errorf("%+v", got)
	}
}

// withoutMissingSpellings leaves out a path that differs from an earlier one only in letter case and names no file. The
// two spellings are one file where the disk ignores case; elsewhere only the first exists.
func withoutMissingSpellings(directory string, paths []string) []string {
	var kept []string
	for _, path := range paths {
		if slices.ContainsFunc(kept, func(earlier string) bool { return strings.EqualFold(earlier, path) }) {
			if _, err := os.Stat(filepath.Join(directory, filepath.FromSlash(path))); os.IsNotExist(err) {
				continue
			}
		}
		kept = append(kept, path)
	}
	return kept
}

// The cases are every library scan of the former TypeScript tests with its raw result: hidden rules included, and the
// errors for bad inputs and broken sources.
func TestScans(t *testing.T) {
	requireAstGrep(t)
	data, err := os.ReadFile("testdata/scans.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []scanCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for index, current := range cases {
		t.Run(fmt.Sprintf("%03d %s", index, current.Name), func(t *testing.T) {
			t.Parallel()
			files := map[string]string{}
			for name, content := range current.Files {
				files[name] = content.Text
				if content.Base64 != "" {
					decoded, err := base64.StdEncoding.DecodeString(content.Base64)
					if err != nil {
						t.Fatal(err)
					}
					files[name] = string(decoded)
				}
			}
			directory := project(t, files)
			for _, name := range current.Directories {
				if err := os.MkdirAll(filepath.Join(directory, filepath.FromSlash(name)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			got := scanProject(directory, current.Kind, withoutMissingSpellings(directory, current.Paths), nil)
			if !reflect.DeepEqual(got, current.Want) && !(current.Want.Error != "" && got.Error == current.Want.Error) {
				t.Errorf("%s %v:\n got %+v\nwant %+v", current.Kind, current.Paths, got, current.Want)
			}
		})
	}
}
