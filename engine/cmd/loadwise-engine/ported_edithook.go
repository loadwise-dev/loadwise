package main

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/edithook"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// hookPackageVariable is the package the hook's starter took this engine from; unlike LOADWISE_PACKAGE_ROOT, the
// checkers do not inherit it.
const hookPackageVariable = "LOADWISE_HOOK_PACKAGE_ROOT"

func init() {
	registerCommand("agent-edit-hook", runEditHook)
}

func runEditHook(args []string) int {
	interrupted := make(chan struct{})
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-signals
		close(interrupted)
	}()
	node := os.Getenv(nodePathVariable)
	if node == "" {
		node, _ = observed.LookPath("node")
	}
	executable, _ := os.Executable()
	edithook.Run(edithook.Options{
		Args: args, Cwd: workingDirectory(), Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Getenv: os.Getenv, LookupEnv: os.LookupEnv, NodePath: node,
		PackageRoot: os.Getenv(hookPackageVariable), Executable: executable,
		Interrupted: interrupted,
	})
	return 0
}
