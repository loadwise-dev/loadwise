package filesindex

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

// provenRules is the rules whose findings in the Dockerfile carry their evidence.
func provenRules(text string, lockfileBeside bool) []string {
	proven := []string{}
	for _, finding := range CheckDockerfile(nil, "Dockerfile", text, &lockfileBeside) {
		if finding.String("confidenceReason") == evidence.ShownWhenConfirmed[finding.RuleID()] {
			proven = append(proven, finding.RuleID())
		}
	}
	return proven
}

func TestDockerfileProofs(t *testing.T) {
	const root, unpinned = "dockerfile-runs-as-root", "dockerfile-unpinned-base-image"
	const install, secret = "dockerfile-npm-install", "dockerfile-secret-in-build"
	cases := []struct {
		name, text string
		want       []string
	}{
		{"server on an official image", "FROM node:22\nEXPOSE 3000\nCMD [\"node\", \"app.js\"]\n", []string{root}},
		{"command-line tool", "FROM node:22\nENTRYPOINT [\"node\", \"cli.js\"]\n", []string{}},
		{"server image that keeps root", "FROM caddy:2-alpine\n", []string{root}},
		{"server image with limited workers", "FROM nginx:1.27\n", []string{}},
		{"installed server with limited workers", "FROM alpine:3.20\nEXPOSE 80\nCMD [\"nginx\", \"-g\", \"daemon off;\"]\n", []string{}},
		{"start script that is not read", "FROM node:22\nEXPOSE 3000\nENTRYPOINT [\"./entrypoint.sh\"]\nCMD [\"node\", \"app.js\"]\n", []string{}},
		{"inherited through a stage", "FROM node:22 AS base\nEXPOSE 3000\nFROM base\nCMD node app.js\n", []string{root}},
		{"image with its own user", "FROM node:22\nEXPOSE 3000\nUSER node\nCMD node app.js\n", []string{}},
		{"image with its own account", "FROM clickhouse/clickhouse-server:24.1\n", []string{}},
		{"no process of its own", "FROM node:22\nEXPOSE 3000\nRUN npm run build\n", []string{}},
		{"development stage", "FROM node:22 AS dev\nEXPOSE 3000\nCMD [\"node\", \"app.js\"]\n", []string{}},
		{"development command", "FROM node:22\nEXPOSE 3000\nCMD [\"pnpm\", \"dev\"]\n", []string{}},
		{"development environment", "FROM node:22\nENV NODE_ENV=development\nEXPOSE 3000\nCMD node app.js\n", []string{}},
		{"account switched at start", "FROM node:22\nRUN apt-get install -y gosu\nEXPOSE 3000\nENTRYPOINT [\"gosu\", \"node\", \"node\", \"app.js\"]\n", []string{}},
		{"unpinned base", "FROM scratch\nFROM alpine:latest\nUSER 1000\n", []string{unpinned}},
		{"editor workspace", "FROM gitpod/workspace-full\nUSER gitpod\n", []string{}},
		{"install over the lockfile", "FROM node:22\nCOPY package-lock.json ./\nRUN npm install\nUSER node\n", []string{install}},
		{"install in the lockfile's folder", "FROM node:22\nWORKDIR /app\nCOPY web/package-lock.json ./web/\nRUN npm --prefix web install && cd web && npm install\nUSER node\n", []string{install}},
		{"install in another folder", "FROM node:22\nWORKDIR /app\nCOPY web/package-lock.json ./web/\nRUN npm --prefix api install\nWORKDIR /app/api\nRUN npm install\nUSER node\n", []string{}},
		{"folder named by a variable", "FROM node:22\nENV HOME_DIR /app\nWORKDIR ${HOME_DIR}\nCOPY package-lock.json $HOME_DIR\nRUN npm install\nUSER node\n", []string{install}},
		{"inherited folder", "FROM node:22 AS base\nWORKDIR /app\nCOPY package-lock.json .\nFROM base\nRUN npm install\nUSER node\n", []string{install}},
		{"mounted lockfile", "FROM node:22\nWORKDIR /app\nRUN --mount=type=bind,source=package-lock.json,target=package-lock.json npm install\nUSER node\n", []string{install}},
		{"lockfile removed first", "FROM node:22\nCOPY package-lock.json ./\nRUN rm -f package-lock.json && npm install\nUSER node\n", []string{}},
		{"env file in the final chain", "FROM node:22 AS build\nCOPY .env .\nFROM build\nUSER node\n", []string{secret}},
		{"env file left behind", "FROM node:22 AS build\nCOPY .env .\nFROM node:22\nUSER node\n", []string{}},
		{"env file in a development image", "FROM node:22 AS dev\nCOPY .env .\nUSER node\n", []string{}},
		{"public settings file", "FROM node:22\nCOPY .env.production .\nUSER node\n", []string{}},
	}
	for _, test := range cases {
		if got := provenRules(test.text, false); !slices.Equal(got, test.want) {
			t.Errorf("%s: proven %v, want %v", test.name, got, test.want)
		}
	}
}

func TestLockfileGlobNeedsTheLockfileBeside(t *testing.T) {
	for source, want := range map[string]int{"package*.json": 1, "./package*.json": 1, "web/package*.json": 0} {
		text := "FROM node:22\nCOPY " + source + " ./\nRUN npm install\nUSER node\n"
		if got := provenRules(text, true); len(got) != want {
			t.Errorf("%s: proven %v, want %d", source, got, want)
		}
	}
}

func TestInactiveWorkflowIsNotProven(t *testing.T) {
	const text = "on: issues\njobs:\n  triage:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo \"${{ github.event.issue.title }}\"\n"
	inactive := unknownWorkflowRepository()
	inactive.RunsWorkflows = false
	findings := CheckGithubActions("packages/tool/.github/workflows/triage.yml", text, inactive)
	if len(findings) != 1 || findings[0].String("contextualReason") != notRunReason || findings[0].String("confidence") != "" {
		t.Fatalf("a workflow that never runs must keep its reason: %v", findings)
	}
}

func TestScriptInjectionProofNeedsAnOutsiderEvent(t *testing.T) {
	cases := []struct {
		name, trigger, field, guard string
		proven                      bool
	}{
		{"issue title on issues", "issues", "github.event.issue.title", "", true},
		{"branch on pull_request_target", "pull_request_target", "github.head_ref", "", true},
		{"branch on pull_request", "pull_request", "github.head_ref", "", false},
		{"branch on workflow_call", "workflow_call", "github.head_ref", "", false},
		{"field of another event", "issues", "github.head_ref", "", false},
		{"opened or labeled", "{issues: {types: [opened, labeled]}}", "github.event.issue.title", "", true},
		{"label added by a maintainer", "{issues: {types: [labeled]}}", "github.event.issue.title", "", false},
		{"one maintainer activity", "{pull_request_target: {types: labeled}}", "github.head_ref", "", false},
		{"job for this event", "[push, issues]", "github.event.issue.title", "    if: github.event_name == 'issues'\n", true},
		{"job for another event", "[pull_request, pull_request_target]", "github.head_ref", "    if: github.event_name == 'pull_request'\n", false},
		{"checked by an earlier job", "issues", "github.event.issue.title", "    if: needs.access.outputs.allowed == 'true'\n", false},
		{"members only", "issue_comment", "github.event.comment.body", "    if: github.event.comment.author_association == 'MEMBER'\n", false},
	}
	for _, test := range cases {
		text := "on: " + test.trigger + "\njobs:\n  triage:\n" + test.guard + "    runs-on: ubuntu-latest\n    steps:\n      - run: echo \"${{ " + test.field + " }}\"\n"
		findings := CheckGithubActions(".github/workflows/triage.yml", text, nil)
		if len(findings) != 1 {
			t.Fatalf("%s: want one finding, got %d", test.name, len(findings))
		}
		if proven := findings[0].String("confidenceReason") == evidence.OutsiderTextInScript; proven != test.proven {
			t.Errorf("%s: proven = %v, want %v", test.name, proven, test.proven)
		}
	}
}
