package lwconfig

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// The rule builds its index from the groups, so a policy that drops them silences it.
func TestQueryPolicyKeepsParallelReadGroups(t *testing.T) {
	const text = `{"parallelReads":[{"from":"@app/reads","exports":["fetchUser","fetchPosts"]}]}`
	policy, err := parseJSON(text)
	if err != nil {
		t.Fatal(err)
	}
	validated, err := ValidateQueryPolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	if got := jskit.JSONStringify(validated); got != text {
		t.Errorf("got %s", got)
	}
}
