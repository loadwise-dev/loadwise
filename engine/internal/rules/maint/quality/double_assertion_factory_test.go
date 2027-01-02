package quality

import (
	"strings"
	"testing"
)

func TestGuardedMockFactoryCasts(t *testing.T) {
	const factory = "((name) => new MockClient(name)) as any as ClientFactory"
	const source = `import { MockClient } from './mock';
export function create() {
  if (process.env.USE_MOCK_CLIENT === 'true') {
    return ` + factory + `;
  }
  return realClient();
}`
	replace := func(before, after string) string { return strings.Replace(source, before, after, 1) }
	for _, sample := range []struct{ name, source, want string }{
		{"explicit mock factory", source, mockFactoryReason},
		{"regular feature flag", replace("USE_MOCK_CLIENT", "USE_CLIENT"), ""},
		{"disabled mock", replace("'true'", "'false'"), ""},
		{"shadowed process", replace("create()", "create(process: Config)"), ""},
		{"shadowed constructor", replace("create()", "create(MockClient: Constructor)"), ""},
		{"production module", replace("./mock", "./client"), ""},
		{"cast data instead of factory", replace(factory, "payload as unknown as ClientFactory"), ""},
		{"fallback branch", replace("return "+factory+";", "return testClient(); } else { return "+factory+";"), ""},
		{"nested callback", replace("return "+factory+";", "return () => { return "+factory+"; };"), ""},
	} {
		got := onlyReason(t, sample.name, "src/create.ts", sample.source, "double-type-assertion", nil)
		if got != sample.want {
			t.Errorf("%s: reason = %q, want %q", sample.name, got, sample.want)
		}
	}
}
