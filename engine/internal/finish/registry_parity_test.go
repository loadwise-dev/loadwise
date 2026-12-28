package finish

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
)

func TestSourceBuilderRegistryMatchesEmbeddedTable(t *testing.T) {
	builders := source.BuildersWith(testEnv(t.TempDir()).SourceBuilderOptions())
	for _, module := range sitefix.Data().BuilderModules {
		// These two modules belong to separate commands, outside the source registry.
		if module.Module == "site-fixes/migrations" || module.Module == "site-fixes/database" {
			continue
		}
		for _, ruleID := range module.Rules {
			if builders[ruleID] == nil {
				t.Errorf("%s has a generated entry but no unique source fix builder", ruleID)
			}
			delete(builders, ruleID)
		}
	}
	for ruleID := range builders {
		t.Errorf("%s has a source fix builder but no generated entry", ruleID)
	}
}
