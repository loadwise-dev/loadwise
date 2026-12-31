package sitefix

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestFilesOverTheFixLimitAreNamed(t *testing.T) {
	findingsIn := func(file string, count int) []*jsv.Object {
		findings := make([]*jsv.Object, count)
		for index := range findings {
			findings[index] = jsv.NewObject(jsv.Member{Key: "ruleId", Value: "some-rule"}, jsv.Member{Key: "file", Value: file})
		}
		return findings
	}
	registry := Registry{"some-rule": nil}
	warnings := AttachSource(append(findingsIn("full.ts", MaxFixesPerFile), findingsIn("over.ts", MaxFixesPerFile+2)...), nil, registry, Options{})
	if strings.Contains(warnings, "full.ts") || strings.Count(warnings, LimitNote("over.ts")) != 1 {
		t.Errorf("warnings %q", warnings)
	}
}
