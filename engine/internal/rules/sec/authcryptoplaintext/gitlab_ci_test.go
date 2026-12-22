package authcryptoplaintext

import (
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestGitlabCiReadsTheTextPositionsOnceForAllJobs(t *testing.T) {
	var pipeline strings.Builder
	pipeline.WriteString("# é makes byte and string offsets differ\n")
	const jobs = 500
	for job := range jobs {
		pipeline.WriteString("job" + strconv.Itoa(job) + ":\n  script:\n    - eval \"$CI_COMMIT_TITLE\"\n")
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	findings := CheckGitlabCi(".gitlab-ci.yml", pipeline.String())

	runtime.ReadMemStats(&after)
	if len(findings) != jobs {
		t.Fatalf("%d findings, want %d", len(findings), jobs)
	}
	// An offset table per job allocates more than 100 MB for this file.
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 50<<20 {
		t.Errorf("allocated %d MB", allocated>>20)
	}
}
