package ormormloop

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
)

func TestCandidateNameUnion(t *testing.T) {
	want := map[string]bool{}
	for _, methods := range []map[string]bool{
		selectExecutors, repoReads, typeormWrites, sequelizeReads, mongoReads, mongoModifiers,
		mongoTerminals, knexReads, ormQueriesKyselyExecutors, mikroOrmReads, payloadReads, libraryMethodNames,
	} {
		for name, enabled := range methods {
			if enabled {
				want[name] = true
			}
		}
	}
	for _, name := range append(requestnode.SupabaseReadSteps.Values(), "findOrCreate", "del", "query", "get", "search", "send") {
		want[name] = true
	}
	for name := range want {
		if !isCandidateName(name) {
			t.Errorf("missing candidate %q", name)
		}
	}
	for name := range candidateNames {
		if !want[name] {
			t.Errorf("unexpected candidate %q", name)
		}
	}
}
