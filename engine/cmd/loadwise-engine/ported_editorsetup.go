package main

import (
	"os"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/editorsetup"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// nodePathVariable is process.execPath of the launcher, which the editor server is started with.
const nodePathVariable = "LOADWISE_NODE_PATH"

func init() {
	registerCommand("editor", func(args []string) int {
		code := 0
		runWhole([]string{"editor"}, args, func() commandResult {
			nodePath := os.Getenv(nodePathVariable)
			if nodePath == "" {
				nodePath, _ = observed.LookPath("node")
			}
			env := &editorsetup.Env{
				Cwd: workingDirectory(), PackageRoot: packageRoot(), NodePath: nodePath,
				NodeVersion: strings.TrimPrefix(os.Getenv(nodeVersionVariable), "v"), Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
				Interactive: system.IsTerminal(os.Stdin) && system.IsTerminal(os.Stdout),
				SignalDirectory: func(root string) (string, bool) {
					return checkrun.EditorSignalDirectory(root, os.Getenv)
				},
				RegisteredSignals: checkrun.RegisteredEditorSignals,
			}
			exitCode, err := env.Run(args)
			if err != nil {
				return standaloneFailure(err)
			}
			code = exitCode
			return commandResult{Code: code}
		})
		return code
	})
}
