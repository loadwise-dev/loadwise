package lazyregexp_test

import (
	"regexp"
	"regexp/syntax"
	"sync"
	"testing"

	// Every rule registers itself, with its patterns, when its package is linked in. checkrun is the rest of a check.
	_ "github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
)

// MustCompile leaves the compiling to the first match, so a pattern that is not valid must fail here.
func TestEveryPatternCompiles(t *testing.T) {
	patterns := lazyregexp.Patterns()
	if len(patterns) < 500 {
		t.Fatalf("only %d patterns are registered", len(patterns))
	}
	for pattern := range patterns {
		if _, err := regexp.Compile(pattern); err != nil {
			t.Error(err)
		}
	}
}

func TestFirstUseByManyGoroutines(t *testing.T) {
	pattern := lazyregexp.MustCompile(`(\w+)=(\d+)`)
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			if match := pattern.FindStringSubmatch("size=12"); len(match) != 3 || match[2] != "12" {
				t.Errorf("match %q", match)
			}
		})
	}
	workers.Wait()
}

func TestAnInvalidPatternFailsEveryMatch(t *testing.T) {
	// Not through MustCompile: the test above reads every pattern given to it.
	pattern := lazyregexp.Invalid("(unclosed")
	for range 2 {
		func() {
			defer func() {
				// A nil pointer that a later match runs into would not name the pattern, and recovering from one ends
				// the process on some Windows machines (golang/go#81238).
				if _, named := recover().(*syntax.Error); !named {
					t.Error("a match of an invalid pattern did not name it")
				}
			}()
			pattern.MatchString("(unclosed")
		}()
	}
}
