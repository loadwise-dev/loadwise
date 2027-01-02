package agentcmd

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestMCPScanPreservesReplayDecision(t *testing.T) {
	originalRoot := PackageRoot
	PackageRoot = func() string { return "." }
	t.Cleanup(func() { PackageRoot = originalRoot })
	markers := []string{"TF_BUILD", "JENKINS_URL", "TEAMCITY_VERSION", "CODEBUILD_BUILD_ID"}
	for _, marker := range markers {
		t.Setenv(marker, "")
	}
	t.Setenv("CI", "")
	t.Setenv("LOADWISE_NO_CACHE", "")
	t.Setenv("LOADWISE_REPLAY", "1")
	check := func(t *testing.T, want string) {
		t.Helper()
		got := ""
		for _, entry := range scanEnvironment("") {
			name, value, _ := strings.Cut(entry, "=")
			if runtime.GOOS == "windows" {
				name = strings.ToUpper(name)
			}
			if name == "LOADWISE_REPLAY" {
				got = value
			}
			if slices.Contains(markers, name) {
				t.Errorf("nested check received %s", name)
			}
		}
		if got != want {
			t.Errorf("nested LOADWISE_REPLAY = %q, want %q", got, want)
		}
	}
	check(t, "1")
	for _, marker := range markers {
		t.Run(marker, func(t *testing.T) {
			t.Setenv(marker, "builder")
			check(t, "")
			t.Setenv("LOADWISE_REPLAY", "0")
			check(t, "0")
		})
	}
	for _, marker := range []string{"CI", "LOADWISE_NO_CACHE"} {
		t.Run(marker, func(t *testing.T) {
			t.Setenv(marker, "1")
			check(t, "")
		})
	}
	t.Run("case sensitivity", func(t *testing.T) {
		t.Setenv("teamcity_version", "builder")
		if runtime.GOOS == "windows" {
			t.Setenv("loadwise_replay", "1")
			check(t, "")
		} else {
			check(t, "1")
		}
	})
}
