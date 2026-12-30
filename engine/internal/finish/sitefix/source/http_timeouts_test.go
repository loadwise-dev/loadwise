package source

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestTimeoutFixPreservesEmptyOptionsComments(t *testing.T) {
	const added = "signal: AbortSignal.timeout(10_000)"
	sourcetest.RunSiteCases(t, "http-call-without-timeout", timeoutFix, []sourcetest.SiteCase{
		{
			Name: "block comment", File: "load.ts", Target: "fetch(",
			Code: "fetch('/items', { /* keep this note */ });",
			Want: "fetch('/items', { " + added + " /* keep this note */ });",
		},
		{
			Name: "line comment", File: "load.ts", Target: "fetch(",
			Code: "fetch('/items', { // keep\r\n});",
			Want: "fetch('/items', { " + added + " // keep\r\n});",
		},
		{
			Name: "empty literal", File: "load.ts", Target: "fetch(",
			Code: "fetch('/items', {});",
			Want: "fetch('/items', { " + added + " });",
		},
	})
}
