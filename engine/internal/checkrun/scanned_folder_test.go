package checkrun

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
)

const noZoomPage = `<!doctype html><html lang="en"><head><title>Orders</title><meta name="viewport" content="width=device-width, user-scalable=no"></head><body><p>Orders</p></body></html>`

// The page is shown only in a frame of its own project. Beside the project lies another one that links to a page of
// the same name, and all of it lies in a folder whose name means demonstration code.
var framedPage = map[string]string{
	"examples/shop/packages/site/package.json":      `{"name":"site"}`,
	"examples/shop/packages/site/tsconfig.json":     `{"include":["src"]}`,
	"examples/shop/packages/site/src/main.ts":       "export const started = true;\n",
	"examples/shop/packages/site/pages/orders.html": noZoomPage,
	"examples/shop/packages/host/frame.html":        `<!doctype html><html lang="en"><head><title>Host</title></head><body><iframe title="Orders" src="/pages/orders.html"></iframe></body></html>`,
	"examples/other/menu.html":                      `<!doctype html><html lang="en"><head><title>Menu</title></head><body><a href="/pages/orders.html">Open</a></body></html>`,
	"elsewhere/notes.txt":                           "Nothing of the project.\n",
}

// findingsFrom are all findings of a command started in a folder, with their files relative to the outer folder.
func findingsFrom(t *testing.T, outer, from string, arguments ...string) []string {
	t.Helper()
	t.Chdir(from)
	result := commandResult(t, from, nil, append(arguments, "--json", "--include-contextual")...)
	var report struct {
		Findings []struct {
			RuleID           string `json:"ruleId"`
			File             string `json:"file"`
			Line             int    `json:"line"`
			ContextualReason string `json:"contextualReason"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("from %s: %v: %s%s", from, err, result.Stderr, result.Stdout)
	}
	findings := []string{}
	for _, finding := range report.Findings {
		file := finding.File
		if !filepath.IsAbs(file) {
			file = filepath.Join(from, file)
		}
		relative, err := filepath.Rel(outer, file)
		if err != nil {
			t.Fatal(err)
		}
		findings = append(findings, fmt.Sprintf("%s:%d %s %s", filepath.ToSlash(relative), finding.Line, finding.RuleID, finding.ContextualReason))
	}
	slices.Sort(findings)
	return findings
}

func TestFindingsDoNotDependOnTheFolderTheScanStartsIn(t *testing.T) {
	outer := writeProject(t, framedPage)
	shop := filepath.Join(outer, "examples", "shop")
	if err := os.Mkdir(filepath.Join(shop, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	site := filepath.Join(shop, "packages", "site")
	scan := func(from string, arguments ...string) []string {
		t.Helper()
		return findingsFrom(t, outer, from, append([]string{"a11y"}, arguments...)...)
	}

	want := scan(shop, "-p", "packages/site")
	if len(want) != 1 || !strings.Contains(want[0], "frame") {
		t.Fatalf("from the repository: %q, want one finding explained by the frame", want)
	}
	for name, start := range map[string]struct {
		from      string
		arguments []string
	}{
		"inside the package":             {site, nil},
		"the parent":                     {filepath.Dir(shop), []string{"-p", "shop/packages/site"}},
		"above everything":               {outer, []string{"-p", "examples/shop/packages/site"}},
		"an unrelated folder":            {filepath.Join(outer, "elsewhere"), []string{"-p", site}},
		"an unrelated folder, by config": {filepath.Join(outer, "elsewhere"), []string{"-p", filepath.Join(site, "tsconfig.json")}},
	} {
		if got := scan(start.from, start.arguments...); !slices.Equal(got, want) {
			t.Errorf("from %s: %q, want %q", name, got, want)
		}
	}
}

func TestAProjectUnderAnExamplesFolderIsNotAnExampleOfItself(t *testing.T) {
	const server = `import { spawn } from 'node:child_process';
import express from 'express';
const app = express();
app.get('/convert', (request, response) => {
  const child = spawn('convert', [String(request.query.name)]);
  child.stdout.pipe(response);
});
app.listen(3000);
`
	outer := writeProject(t, map[string]string{
		"examples/shop/package.json":       `{"name":"shop","dependencies":{"express":"4"}}`,
		"examples/shop/tsconfig.json":      `{"include":["src","examples"],"compilerOptions":{"strict":true}}`,
		"examples/shop/src/app.ts":         server,
		"examples/shop/examples/server.ts": server,
		"examples/shop/deploy/nginx.conf":  "server {\n  listen 443 ssl;\n  ssl_protocols TLSv1 TLSv1.1;\n}\n",
	})
	shop := filepath.Join(outer, "examples", "shop")
	for command, ruleID := range map[string]string{"rel": "child-process-without-error-listener", "sec": "express-missing-helmet"} {
		inside := findingsFrom(t, outer, shop, command)
		if !slices.ContainsFunc(inside, func(finding string) bool {
			return strings.Contains(finding, "/src/app.ts:") && strings.Contains(finding, ruleID) &&
				!strings.HasSuffix(finding, seccore.TestSourceReason)
		}) {
			t.Fatalf("%s from the project: %q, want %s outside an example", command, inside, ruleID)
		}
		if command == "sec" && !slices.ContainsFunc(inside, func(finding string) bool {
			return strings.Contains(finding, "/deploy/nginx.conf:") && !strings.HasSuffix(finding, seccore.TestSourceReason)
		}) {
			t.Fatalf("sec from the project: %q, want the nginx file outside an example", inside)
		}
		for _, start := range []struct{ from, project string }{{outer, "examples/shop"}, {filepath.Dir(shop), "shop"}} {
			if above := findingsFrom(t, outer, start.from, command, "-p", start.project); !slices.Equal(above, inside) {
				t.Errorf("%s from %s: %q, want %q", command, start.from, above, inside)
			}
		}
	}
}
