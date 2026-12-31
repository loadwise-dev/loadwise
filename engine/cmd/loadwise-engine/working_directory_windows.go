package main

import "github.com/loadwise-dev/loadwise/engine/internal/agentcmd"

// currentDirectory is the folder the command runs in, spelled as system.EnteredPath does.
func currentDirectory() (string, error) {
	return agentcmd.WorkingDirectory()
}
