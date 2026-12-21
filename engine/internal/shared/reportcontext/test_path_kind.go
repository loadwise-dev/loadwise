package reportcontext

// TestPathKind is testPathKind of lib/shared/analysis/execution-context.ts for a project-relative path: "fixture",
// "helper", "e2e", "test-file", "test-directory", or "" for none.
func TestPathKind(file string) string {
	return testPathKind(file)
}
