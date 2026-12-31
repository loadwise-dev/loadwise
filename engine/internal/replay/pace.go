package replay

import (
	"errors"
	"sync/atomic"
	"time"
)

// pace foretells whether storing ends within its budget. Reading the stamps of a large project's files takes most of
// the time, and on a busy machine it can take longer than the budget: then nothing is stored, so the caller should
// not wait for the whole of it. nil foretells nothing.
type pace struct {
	// began is when the storing began, and stamping when the reading of stamps did.
	began, stamping time.Time
	budget          time.Duration
	// questions are how many the reading of stamps answers, and answered how many it has.
	questions int64
	answered  atomic.Int64
}

const (
	// paceSample is the part of the budget the reading of stamps has to take before its speed says anything.
	paceSample = 5
	// paceMargin is how many times over the budget the foreseen time has to be: the speed varies with what else the
	// machine does, and giving up a result that would have been stored costs the next check its scan.
	paceMargin = 1.5
)

// errHopeless is what every worker that reads stamps is told when the rest would take too long.
var errHopeless = errors.New("replay: storing cannot end in time")

// start is called before the questions are answered.
func (speed *pace) start(directories map[string]*asked) {
	if speed == nil {
		return
	}
	speed.stamping = time.Now()
	for _, together := range directories {
		speed.questions += int64(len(together.questions))
	}
}

// answer counts answered questions and reports an error when the rest would go far beyond the budget.
func (speed *pace) answer(count int) error {
	if speed == nil {
		return nil
	}
	answered := speed.answered.Add(int64(count))
	stamping := time.Since(speed.stamping)
	if answered >= speed.questions || stamping < speed.budget/paceSample {
		return nil
	}
	foreseen := speed.stamping.Sub(speed.began).Seconds() + stamping.Seconds()*float64(speed.questions)/float64(max(answered, 1))
	if foreseen > paceMargin*speed.budget.Seconds() {
		return errHopeless
	}
	return nil
}
