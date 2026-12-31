package main

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/agentcmd"
)

func init() {
	registerCommand("agent", func(args []string) int { return agentcmd.Run(args, os.Stdout, os.Stderr) })
}
