package reportcontext

// TestPathKind returns the test kind of a project-relative path: "fixture", "helper", "e2e", "test-file",
// "test-directory", or "" for none.
func TestPathKind(file string) string {
	return testPathKind(file)
}
