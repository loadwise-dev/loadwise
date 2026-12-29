package yamlkit

import "testing"

func TestComposeEmptyKeyBlockMapWithCommentDoesNotPanic(t *testing.T) {
	source := "# leading comment\n: value\n"
	doc := ParseDocument(source, nil)
	if doc == nil {
		t.Fatal("expected document")
	}
	if doc.Contents == nil {
		t.Fatal("expected map contents")
	}
}
