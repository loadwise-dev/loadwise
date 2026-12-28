package contracts

import (
	"errors"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/gittest"
)

func TestATimedOutBaseReadIsNotAnUnavailableFile(t *testing.T) {
	const item = `syntax = "proto3"; message Item { string id = 1; }`
	protobuf := committedProject(t, map[string]string{"item.proto": item})
	writeFiles(t, protobuf, map[string]string{"item.proto": strings.Replace(item, "string id", "int64 id", 1)})
	graphql := committedProject(t, map[string]string{"schema.graphql": "type Query { id: ID }"})
	writeFiles(t, graphql, map[string]string{"schema.graphql": "type Query { name: ID }"})
	const router = "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); " +
		"export const api = t.router({ get: t.procedure.query(() => null) });"
	trpc := committedProject(t, map[string]string{"api.ts": router})
	writeFiles(t, trpc, map[string]string{"api.ts": strings.Replace(router, "get:", "list:", 1)})
	for _, test := range []struct{ subcommand, directory string }{
		{"show", graphql}, {"cat-file", trpc}, {"grep", trpc}, {"ls-tree", protobuf}, {"merge-base", protobuf},
	} {
		t.Run(test.subcommand, func(t *testing.T) {
			gittest.StallGit(t, gittest.OpenOutput, test.subcommand)
			report, err := Check(test.directory, "HEAD", everyFile)
			// A failure to find the base ends the comparison; any later one leaves the rest of the report standing.
			if errors.Is(err, system.ErrGitTimeout) {
				return
			}
			if err != nil || !report.Incomplete || !strings.Contains(strings.Join(report.Stderr, "\n"), system.ErrGitTimeout.Error()) {
				t.Fatalf("got report %+v and error %v", report, err)
			}
		})
	}
}

func TestOnlyAnswersOfGitCountAsAnswers(t *testing.T) {
	status := func(code int) system.GitResult { return system.GitResult{Status: &code, OK: code == 0} }
	refused := func(code int, message string) system.GitResult {
		return system.GitResult{Status: &code, Stderr: message}
	}
	for _, test := range []struct {
		name   string
		result system.GitResult
		want   string
	}{
		{"success", status(0), ""},
		{"no match", status(1), ""},
		{"missing path", refused(128, "fatal: path does not exist"), ""},
		{"usage", refused(129, "usage: git show"), ""},
		{"output limit", system.GitResult{Error: system.ErrGitOutputLimit}, ""},
		{"crash", status(0xC0000142), "exit code 3221225794"},
		{"start failure", system.GitResult{Error: errors.New("cannot start")}, "cannot start"},
	} {
		err := unanswered(test.result)
		if (err == nil) != (test.want == "") || err != nil && !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %v, want %q", test.name, err, test.want)
		}
	}
}
