package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// Full scans and changed-lines scans must agree on which files are copies.
func TestScanMarksCopiedFiles(t *testing.T) {
	const legacy = "export function visit() { var visited = 1; return visited; }\n"
	newFS := func() vfs.FS {
		return (&preparationFS{FS: vfstest.FromMap(map[string]string{
			"/repo/package.json":             `{"name":"harbor-shop"}`,
			"/repo/scripts/generate-menu.js": "import fs from 'node:fs';\nfs.writeFileSync('src/menu.js', 'x');\n",
			"/repo/src/menu.js":              legacy,
			"/repo/src/slider.js":            "/*! Slider 2.3.1 | (c) Ada Moss | MIT */\n" + legacy,
			"/repo/src/cart.js":              "/* Copyright (c) 2020 Harbor Trading Ltd. */\n" + legacy,
		}, true)}).withProgram()
	}
	copies := map[string]bool{"src/menu.js": true, "src/slider.js": true, "src/cart.js": false}
	for _, changed := range [][]string{nil, {"src/menu.js", "src/slider.js", "src/cart.js"}} {
		files := newFS()
		host := ScanHost{WithoutGit: true, WorkerLimit: 1, NewWorkerFS: newFS, ChangedFiles: changed,
			NoteOnce: func(_, _ string) {}, NoteFlowSkips: func([]model.SkippedFile) {},
			LanguageOf: func(string) (string, bool) { return "", false },
			CreateResolver: func(root string, sources, declarations []string) model.ModuleResolver {
				return maintinputs.CreateResolver(files, root, sources, declarations, nil)
			},
		}
		result, err := Scan(files, host, "/repo", model.MaintainabilityPolicy{}, model.ScanOptions{})
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		for _, finding := range result.Findings {
			copied, expected := copies[finding.File()]
			if finding.RuleID() != "var-declaration" || !expected {
				continue
			}
			seen++
			if (finding.String("contextualReason") != "") != copied {
				t.Errorf("changed %v: %s has reason %q", changed, finding.File(), finding.String("contextualReason"))
			}
		}
		if seen != len(copies) {
			t.Errorf("changed %v: %d var declarations reported, want %d", changed, seen, len(copies))
		}
	}
}
