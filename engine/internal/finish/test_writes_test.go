package finish

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOnlyWriteRulesInTestSourcesGetTheTestContext(t *testing.T) {
	directory := t.TempDir()
	// The checkout itself lies below a tests folder; only the path inside the owning package counts.
	checkout := filepath.Join(directory, "tests", "checkout")
	if err := os.MkdirAll(checkout, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "package.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	classify := testEnv(checkout).TestWriteClassifier()
	inCheckout := func(file string) string { return filepath.Join(checkout, filepath.FromSlash(file)) }
	for _, file := range []string{"service.spec.ts", "src/model.test.mts", "test/integration/setup.ts", "src/__tests__/setup.js"} {
		for _, rule := range []string{"prisma-dependent-writes", "drizzle-unfiltered-write"} {
			if classify(inCheckout(file), rule) == "" {
				t.Errorf("%s %s: no context", file, rule)
			}
		}
		if got := classify(inCheckout(file), "pg-transaction-on-pool"); got != "" {
			t.Errorf("%s: a rule that is no write advisory got %q", file, got)
		}
	}
	for _, file := range []string{"src/service.ts", "src/contest/setup.ts", "src/testing-service.ts", "src/testimonials.js"} {
		if got := classify(inCheckout(file), "drizzle-unfiltered-write"); got != "" {
			t.Errorf("%s: %q", file, got)
		}
	}
}
