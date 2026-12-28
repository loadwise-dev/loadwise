// Package jsretest holds what the tests of linear-time text readers share.
package jsretest

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// generousLimit is far above what linear work on these sizes takes on a slow busy machine, and far below what
// quadratic work takes.
const generousLimit = 20 * time.Second

// FinishesSoon fails the test when the work does not finish within the limit.
func FinishesSoon(t *testing.T, work func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		work()
	}()
	select {
	case <-done:
	case <-time.After(generousLimit):
		t.Fatal("did not finish: the work is no longer linear")
	}
}

// Hostile repeats the unit to a size at which quadratic work never finishes in time.
func Hostile(unit string) string {
	const size = 512 << 10
	return strings.Repeat(unit, size/len(unit)+1)
}

// Texts are random joins of the atoms, the same on every run.
func Texts(count int, atoms ...string) []string {
	random := rand.New(rand.NewPCG(1, 2))
	texts := make([]string, count)
	for index := range texts {
		var text strings.Builder
		for range random.IntN(30) {
			text.WriteString(atoms[random.IntN(len(atoms))])
		}
		texts[index] = text.String()
	}
	return texts
}
