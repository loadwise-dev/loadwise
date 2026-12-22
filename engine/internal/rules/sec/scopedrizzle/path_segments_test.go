package scopedrizzle

import (
	"strings"
	"testing"
	"time"
)

func TestALongRedactionPathIsReadInTime(t *testing.T) {
	const names = 64 << 10
	start := time.Now()
	if segments, ok := pathSegments(strings.Repeat("a.", names) + "a"); !ok || len(segments) != names+1 {
		t.Errorf("%d segments, %v", len(segments), ok)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %v", elapsed)
	}
}
