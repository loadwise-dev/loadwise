package changes

import (
	"strings"
	"testing"
)

func TestAMissingCommitIsNamed(t *testing.T) {
	unborn := newRepository(t)
	repository := newRepository(t)
	write(t, repository, "a.ts", "export const one = 1;\n")
	commitAll(t, repository)
	for _, test := range []struct{ name, root, ref, want string }{
		{"unknown ref", repository, "nope", "Git cannot find the commit or branch `nope`."},
		{"HEAD before the first commit", unborn, "HEAD", "the current branch has no commit yet."},
		{"a ref before the first commit", unborn, "main", "the current branch has no commit yet."},
	} {
		for _, reader := range rangeReaders {
			_, err := reader.read(test.root, Selection{Since: test.ref})
			if err == nil || !strings.HasPrefix(err.Error(), "--changed-since could not read git changes: "+test.want) {
				t.Errorf("%s, %s: %v", test.name, reader.name, err)
			}
		}
	}
}
