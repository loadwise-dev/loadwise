package main

import (
	"fmt"
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/editorserver"
)

func init() { registerCommand("lsp", runLanguageServer) }

// runLanguageServer is `loadwise lsp`.
func runLanguageServer(args []string) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		writeReport(editorserver.Usage + "\n")
		return 0
	}
	parent, err := editorserver.ParseArguments(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return usageExitCode
	}
	executable, err := os.Executable()
	if err != nil {
		fail(err)
	}
	// An idle server keeps little; a scan is its own process.
	return editorserver.Run(editorserver.Options{Input: os.Stdin, Output: os.Stdout, Engine: executable,
		PackageRoot: packageRoot()}, parent)
}
