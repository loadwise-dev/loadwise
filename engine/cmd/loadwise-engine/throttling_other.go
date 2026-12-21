//go:build !windows

package main

// avoidPowerThrottling matters only on Windows, which guesses which processes are background work.
func avoidPowerThrottling() {}
