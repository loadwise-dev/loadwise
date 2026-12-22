package plan

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

func TestAContractComparisonThatCannotRunIsKept(t *testing.T) {
	directory := t.TempDir()
	scope := &ChangedScope{Ref: "HEAD"}
	scope.compareContracts(&lwconfig.CheckOptions{Directory: directory, Cwd: directory})
	if scope.ContractErr == nil || scope.Contracts != nil {
		t.Fatalf("a folder without Git has no comparison: %v, %v", scope.Contracts, scope.ContractErr)
	}
}
