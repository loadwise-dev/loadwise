package fixkit_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
)

// A rewrite that would drop a comment is withheld, so a comment must not be confused with a slash in other syntax.
func TestCommentsAreToldApartFromOtherSlashes(t *testing.T) {
	for text, want := range map[string]bool{
		"queue.add(`a-${id}`, data /* note */);":   true,
		"log(`n=${n}`); // keep":                   true,
		"log(`${a}-${ { b: 1 }.b }`); // nested":   true,
		"const half = total / 2; // rounded later": true,
		`const pattern = /a\/\//;`:                 false,
		"const url = `${base}//x`;":                false,
		`if (ok) return /\/*x/.test(path);`:        false,
		"const ratio = (a + b) / c / d;":           false,
	} {
		if got := fixkit.HasCommentBetween(text, 0, len(text)); got != want {
			t.Errorf("%s: comment %v, want %v", text, got, want)
		}
	}
}

func TestNewImportKeepsTheByteOrderMarkShebangAndDirectiveFirst(t *testing.T) {
	for _, preamble := range []string{"\uFEFF", "#!/usr/bin/env node\n", "'use strict';\n"} {
		text := preamble + "run();\n"
		file := sitefix.NewFile("a.ts", "/a.ts", text, nil)
		edit := fixkit.NewImportInsertion(text, file.Source, nil, []string{"import { eq } from 'drizzle-orm';"})
		fixed := text[:edit.Start] + edit.NewText + text[edit.End:]
		if want := preamble + "import { eq } from 'drizzle-orm';\n"; fixed[:min(len(want), len(fixed))] != want {
			t.Errorf("%q: %q", preamble, fixed)
		}
	}
}
