package replay

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func TestStoringThatCannotEndInTimeIsGivenUpEarly(t *testing.T) {
	root := t.TempDir()
	paths := map[string]observed.Kind{}
	for index := range 40 {
		file := filepath.Join(root, fmt.Sprintf("folder%d", index), "file")
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		paths[file] = observed.IsFile
	}
	observe := func(budget time.Duration) error {
		build := newBuilder()
		build.speed = &pace{began: time.Now(), budget: budget}
		return build.observeAll(paths)
	}
	if err := observe(time.Nanosecond); err == nil || err.Error() != wouldExceedBudget+" 1ns" {
		t.Errorf("far beyond the budget: %v, want storing given up", err)
	}
	if err := observe(time.Hour); err != nil {
		t.Errorf("within the budget: %v", err)
	}
}

func TestThePaceIsJudgedByWhatIsLeft(t *testing.T) {
	const budget = 5 * time.Second
	cases := []struct {
		name            string
		stamping        time.Duration
		answered, total int64
		givenUp         bool
	}{
		{"too early to tell", 500 * time.Millisecond, 1, 1000, false},
		{"fast enough", 2 * time.Second, 500, 1000, false},
		{"a little over the budget", 2 * time.Second, 300, 1000, false},
		{"far over the budget", 2 * time.Second, 100, 1000, true},
		{"all answered", 9 * time.Second, 1000, 1000, false},
	}
	for _, one := range cases {
		started := time.Now().Add(-one.stamping)
		speed := &pace{began: started, stamping: started, budget: budget, questions: one.total}
		if err := speed.answer(int(one.answered)); (err != nil) != one.givenUp {
			t.Errorf("%s: %v, want given up %v", one.name, err, one.givenUp)
		}
	}
}
