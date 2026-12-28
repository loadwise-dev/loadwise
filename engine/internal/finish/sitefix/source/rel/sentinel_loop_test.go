package rel

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

// The read past the end is what flushes the last field, so tightening the bound would lose it.
func TestTheLoopBoundFixDeclinesASentinelLoop(t *testing.T) {
	project := sourcetest.NewProject(t, Builders(), map[string]string{"a.js": "for (let i = 0; i <= text.length; i++) {\n" +
		"  const ch = text[i] || ',';\n  if (ch === ',') { out.push(current); current = ''; } else current += ch;\n}\n"})
	fix := project.Build(t, "loop-index-past-length", "a.js", "i <= text.length",
		jsv.Member{Key: "line", Value: 1.0}, jsv.Member{Key: "column", Value: 17.0})
	if fix != nil {
		t.Errorf("fix = %+v", fix)
	}
}
