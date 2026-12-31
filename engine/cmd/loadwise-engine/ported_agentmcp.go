package main

import "github.com/loadwise-dev/loadwise/engine/internal/agentcmd"

// `loadwise agent mcp` is answered by the "agent" command (ported_agent.go); it needs these from this package.
func init() {
	agentcmd.PackageRoot = packageRoot
	agentcmd.SendCrashReport = sendCrashReport
}
