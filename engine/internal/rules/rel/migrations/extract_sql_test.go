package migrations

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

func TestFindNameQuotedCaseSensitiveUnquotedInsensitive(t *testing.T) {
	cases := []struct {
		name      string
		sql       string
		ident     string
		from      int
		wantSub   string
		wantFound bool
	}{
		{
			name:      "quoted branch matches exact case and skips wrong case",
			sql:       `ALTER TABLE t DROP COLUMN "userid", DROP COLUMN "userId"`,
			ident:     "userId",
			from:      0,
			wantSub:   `"userId"`,
			wantFound: true,
		},
		{
			name:      "quoted branch does not match wrong case alone",
			sql:       `ALTER TABLE t DROP COLUMN "userid"`,
			ident:     "userId",
			from:      0,
			wantFound: false,
		},
		{
			name:      "unquoted branch matches case-insensitively",
			sql:       `ALTER TABLE t DROP COLUMN USERID`,
			ident:     "userId",
			from:      0,
			wantSub:   "USERID",
			wantFound: true,
		},
		{
			name:      "skips wrong-case quoted and finds unquoted match",
			sql:       `ALTER TABLE t DROP COLUMN "USERID", DROP COLUMN userid`,
			ident:     "userId",
			from:      0,
			wantSub:   "userid",
			wantFound: true,
		},
		{
			name:      "returns earliest match between quoted exact and unquoted",
			sql:       `ALTER TABLE t DROP COLUMN "userId", DROP COLUMN USERID`,
			ident:     "userId",
			from:      0,
			wantSub:   `"userId"`,
			wantFound: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := newSourceText(tc.sql)
			input := jsre.NewInput(tc.sql)
			got := findName(source, input, tc.ident, tc.from)
			if !tc.wantFound {
				if got != -1 {
					t.Fatalf("findName(%q, %q) = %d, want -1", tc.sql, tc.ident, got)
				}
				return
			}
			want := strings.Index(tc.sql, tc.wantSub)
			if got != want {
				t.Fatalf("findName(%q, %q) = %d, want %d (%q)", tc.sql, tc.ident, got, want, tc.wantSub)
			}
		})
	}
}
