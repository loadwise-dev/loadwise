package sitefix

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestKeystoneIndexFixTargets(t *testing.T) {
	const file = "schema.prisma"
	files := loadedFiles{file: "@@index([shopId])\n"}
	for _, ruleID := range []string{"index-redundant-prefix", "index-missing-foreign-key"} {
		registry := Registry{ruleID: func(Input) *Result {
			return &Result{Edits: []Edit{{End: len(files[file])}}}
		}}
		for _, generated := range []bool{false, true} {
			finding := jsv.NewObject(jsv.Member{Key: "ruleId", Value: ruleID}, jsv.Member{Key: "file", Value: file},
				jsv.Member{Key: "line", Value: 1.0}, jsv.Member{Key: "column", Value: 1.0})
			if generated {
				finding.Set("schemaGenerator", "Keystone")
			}
			if stderr := AttachSource([]*jsv.Object{finding}, files, registry, Options{NoComments: true}); stderr != "" {
				t.Fatal(stderr)
			}
			if offered := finding.Object("fix") != nil; offered == generated {
				t.Errorf("generated=%v %s offered fix=%v", generated, ruleID, offered)
			}
		}
	}
}
