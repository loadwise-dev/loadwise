package reportcontextunit

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func TestOperationTablesKeepOrder(t *testing.T) {
	if got := ServiceLoopOperationsPackageOperations[0].Family; got != "typeorm" {
		t.Fatalf("first family %s", got)
	}
	if got := jskit.NewSet("a").Len(); got != 1 {
		t.Fatal("set")
	}
	if !PrismaOperations.Has("$executeRawUnsafe") || PrismaOperations.Len() != 21 {
		t.Fatalf("prisma operations: %d", PrismaOperations.Len())
	}
}
