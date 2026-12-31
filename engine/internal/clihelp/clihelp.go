// Package clihelp holds what every `loadwise <command> --help` prints, once. The commands print these texts, and
// completion and option suggestions read them.
package clihelp

import (
	"embed"
	"strings"
)

//go:embed texts/*.txt
var texts embed.FS

// sharedWith names the command whose text another command prints.
var sharedWith = map[string]string{
	"baseline prune":        "baseline",
	"editor setup":          "editor",
	"maint agent":           "agent",
	"perf agent":            "agent",
	"agent forget":          "agent triage",
	"perf contracts":        "rel contracts",
	"perf migrations":       "rel migrations",
	"agent verdicts add":    "agent verdicts",
	"agent verdicts list":   "agent verdicts",
	"agent verdicts revoke": "agent verdicts",
	"agent verdicts stats":  "agent verdicts",
}

// Text is the help of a command such as "rel contracts" without its final newline, "" for a command that has none.
// The text of "" is the top-level usage up to its documentation line (Root).
func Text(command string) string {
	if shared, ok := sharedWith[command]; ok {
		command = shared
	}
	name := strings.ReplaceAll(command, " ", "_")
	if command == "" {
		name = "root"
	}
	content, err := texts.ReadFile("texts/" + name + ".txt")
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
}

// Root is the top-level usage, which ends with the package's documentation address.
func Root(homepage string) string {
	return Text("") + "\nDocumentation: " + homepage
}
