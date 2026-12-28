package pgquery

import (
	"errors"
	"strings"
	"testing"
)

func TestARunOfCommentOpeningsIsNotLexed(t *testing.T) {
	_, err := ParseSync("SELECT 1; " + strings.Repeat("/*", 64<<10))
	var failure *SqlError
	if !errors.As(err, &failure) || !strings.Contains(failure.Message, "comment openings") {
		t.Errorf("error = %v", err)
	}
}

func TestCommentBannersAreParsed(t *testing.T) {
	banner := "/" + strings.Repeat("*", 64<<10) + "/\n/*+*/ SELECT 1;\n-- " + strings.Repeat("=", 64<<10)
	if _, err := Parse(banner); err != nil {
		t.Error(err)
	}
}
