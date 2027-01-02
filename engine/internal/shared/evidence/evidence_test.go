package evidence

import "testing"

func TestMatchesRequiresKnownPrimaryAndNonEmptyReason(t *testing.T) {
	if Matches("unknown-rule-id", "some reason") {
		t.Fatal("unknown rule must not match")
	}
	if Matches("floating-promise", "") {
		t.Fatal("empty reason must not match")
	}
	if !Matches("floating-promise", DiscardedRejection) {
		t.Fatal("expected primary proof to match")
	}
	if Matches("floating-promise", "unrelated reason") {
		t.Fatal("unrelated reason must not match")
	}
}
