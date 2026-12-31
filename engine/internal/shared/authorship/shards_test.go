package authorship

import (
	"fmt"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// Enough findings for several shards, about every kind of file that needs another part of the project to judge.
func shardedProject() (map[string]string, []string) {
	const notice = "/*!\n * Gridly Core 3.4.1\n * https://gridly.example/\n * Copyright 2019 Ada Moss\n */\nvar state = 1;\n"
	project := houseProject("web/js/shared.js", notice)
	project["codegen.yml"] = "generates:\n  src/types/api.ts:\n    plugins: [typescript]\n"
	project["src/types/api.ts"] = "export type Order = { id: string };\n"
	project["src/vendor/helpers.ts"] = "/* Copyright (c) 2015 Ada Moss */\nvar state = 1;\n"
	for folder := range 80 {
		project[fmt.Sprintf("src/part%d/view.ts", folder)] = houseNotice + "export const view = 1;\n"
	}
	files := []string{}
	for file := range project {
		files = append(files, file)
	}
	slices.Sort(files)
	return project, files
}

func TestShardsJudgeLikeOneJudge(t *testing.T) {
	project, inventory := shardedProject()
	disk := make(map[string]string)
	for file, text := range project {
		disk["/shop/"+file] = text
	}
	judged := func(workers int) []string {
		judge := NewJudge(vfstest.FromMap(disk, true), "/shop", func() []string { return inventory })
		reasons := []string{}
		// The second round meets the shards of the first.
		for range 2 {
			findings := []*rule.Finding{}
			for _, file := range inventory {
				for _, ruleID := range []string{"god-function", deletionRule, "god-function"} {
					findings = append(findings, rule.NewFinding(file, 1, 1, ruleID, ""))
				}
			}
			judge.Contextualize(findings, workers)
			for _, finding := range findings {
				reasons = append(reasons, finding.RuleID()+" "+finding.File()+" "+finding.String("contextualReason"))
			}
		}
		if sharded := len(judge.shards) > 1; sharded != (workers > 1) {
			t.Fatalf("%d workers: sharded %v", workers, sharded)
		}
		return reasons
	}
	alone := judged(1)
	for file, want := range map[string]string{"src/types/api.ts": writtenReason, "web/js/shared.js": upstreamReason, "src/part1/view.ts": ""} {
		if !slices.Contains(alone, "god-function "+file+" "+want) {
			t.Errorf("%s does not have the reason %q", file, want)
		}
	}
	if together := judged(8); !slices.Equal(alone, together) {
		t.Errorf("one judge and shards disagree")
	}
}
