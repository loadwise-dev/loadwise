package main

import "github.com/loadwise-dev/loadwise/engine/internal/agentreview"

// `agent triage` scans in this process, set up as a check is.
func init() {
	agentreview.PackageRoot = packageRoot
	agentreview.BeforeScan = func() {
		avoidPowerThrottling()
		tuneGC(checkEngines)
	}
}
