package fix

// Interactive fixing and its prompt: each fix is shown and applied only after a yes.

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/syntaxops"
)

func (session *Session) validateInteractive(v values) error {
	for _, name := range []string{"apply", "yes", "all", "id", "dry-run", "handoff", "json", "patch", "reverse", "record-reversal", "polyglot-preview"} {
		_, isBoolean := v.Booleans[name]
		_, isList := v.Multiples[name]
		if isBoolean || isList || v.given(name) {
			return errors.New("--interactive cannot be combined with --" + name + ".")
		}
	}
	if !session.StdinTTY {
		return errors.New("--interactive must be run in a terminal.")
	}
	return nil
}

func commonIndentation(rows ...[]string) int {
	width := -1
	for _, row := range slices.Concat(rows...) {
		if jskit.Trim(row) == "" {
			continue
		}
		if found := len(indentationOf(row)); width < 0 || found < width {
			width = found
		}
	}
	if width < 0 {
		return math.MaxInt
	}
	return width
}

// changeLines shows a change; unchanged lines at either end are context, so the reader sees exactly which change.
func changeLines(change edit.Change) []string {
	removed, added := edit.SplitRows(change.Before), edit.SplitRows(change.After)
	region, indentation := edit.ChangedRows(removed, added), commonIndentation(removed, added)
	var lines []string
	show := func(marker string, rows []string) {
		for _, row := range rows {
			lines = append(lines, "    "+marker+row[min(indentation, len(row)):])
		}
	}
	show("  ", removed[:region.First])
	show("- ", removed[region.First:region.BeforeEnd])
	show("+ ", added[region.First:region.AfterEnd])
	show("  ", removed[region.BeforeEnd:])
	return lines
}

// errInterrupted is Ctrl+C at a prompt. Unlike q, it also cancels the approvals given so far.
var errInterrupted = errors.New("interrupted")

// interruptWait is how long the end of the input waits for the Ctrl+C that may have caused it.
const interruptWait = 200 * time.Millisecond

type prompt struct {
	session    *Session
	interrupts <-chan os.Signal
}

// openPrompt takes Ctrl+C until close, so a run asks only while it waits for an answer.
func (session *Session) openPrompt() (asking *prompt, closePrompt func()) {
	// One reader serves every prompt: a second one would lose the line that the first still waits for.
	if session.answers == nil {
		answers := make(chan string)
		session.answers = answers
		go func() {
			defer close(answers)
			for scanner := bufio.NewScanner(session.Stdin); scanner.Scan(); {
				answers <- scanner.Text()
			}
		}()
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	return &prompt{session, interrupts}, func() { signal.Stop(interrupts) }
}

// ended is the answer at the end of the input. Ctrl+C on Windows ends the read too, and must not count as a q, which
// keeps the approvals given so far.
func (asking *prompt) ended() (string, error) {
	select {
	case <-asking.interrupts:
		return "", errInterrupted
	case <-time.After(interruptWait):
		return "q", nil
	}
}

// ask returns y, n, a or q; an empty answer means n and the end of the input q.
func (asking *prompt) ask(question string, allowAll bool) (string, error) {
	for {
		asking.session.print(question)
		select {
		case <-asking.interrupts:
			return "", errInterrupted
		case line, open := <-asking.session.answers:
			answer := strings.ToLower(jskit.Trim(line))
			switch {
			case !open:
				return asking.ended()
			case answer == "":
				return "n", nil
			case answer == "y" || answer == "n" || answer == "q" || allowAll && answer == "a":
				return answer, nil
			}
		}
	}
}

// askForApprovals are the fixes the user chose.
func (session *Session) askForApprovals(classified *Classified, markContext bool) ([]*jsv.Object, error) {
	if len(classified.Automatic) == 0 && len(classified.Review) == 0 {
		return nil, nil
	}
	asking, closePrompt := session.openPrompt()
	defer closePrompt()
	var approved []*jsv.Object
	approveAutomatic := false
	for index, finding := range slices.Concat(classified.Automatic, classified.Review) {
		needsReview := index >= len(classified.Automatic)
		if approveAutomatic && !needsReview {
			approved = append(approved, finding)
			continue
		}
		session.printFixes([]*jsv.Object{finding}, markContext)
		for _, change := range CandidateOf(finding).Changes {
			session.line(fmt.Sprintf("    %s:%d", change.File, change.Line))
			for _, line := range changeLines(change) {
				session.line(line)
			}
		}
		question := "Apply this fix? [y/N/a/q] "
		if needsReview {
			question = "Apply this review-marked fix? [y/N/q] "
		}
		answer, err := asking.ask(question, !needsReview)
		if err != nil {
			return nil, err
		}
		switch answer {
		case "q":
			return approved, nil
		case "a":
			approveAutomatic = true
			approved = append(approved, finding)
		case "y":
			approved = append(approved, finding)
		}
	}
	return approved, nil
}

// combineApproved: each approved removal was shown alone, so two from the same import or export list would overlap.
// Those are replaced by one edit that removes them all. A list that cannot be matched entry by entry keeps its separate
// edits, which the overlap check then refuses.
func combineApproved(approved []*jsv.Object) error {
	groups := jskit.NewMap[string, []*jsv.Object]()
	for _, finding := range approved {
		rule, generated := finding.Str("ruleId"), finding.Object("fix")
		if changes := changeObjects(generated); len(changes) == 1 && (rule == "unused-import" || rule == "unused-export" && needsSelection(generated)) {
			change := changes[0]
			key := jskit.JSONStringify([]any{rule, change.Get("file"), change.Get("line"), change.Get("before")})
			group, _ := groups.Get(key)
			groups.Set(key, append(group, change))
		}
	}
	var failure error
	groups.Each(func(key string, removals []*jsv.Object) {
		if len(removals) < 2 || failure != nil {
			return
		}
		afters := make([]string, len(removals))
		for index, removal := range removals {
			afters[index] = removal.Str("after")
		}
		rule := "unused-export"
		if strings.HasPrefix(key, `["unused-import"`) {
			rule = "unused-import"
		}
		combined, found, err := syntaxops.CombineBindings(rule, removals[0].Str("before"), afters)
		if err != nil {
			failure = err
			return
		}
		for _, removal := range removals {
			if found {
				removal.Set("after", combined)
			}
		}
	})
	return failure
}

// approveInteractively asks about each classified fix. An interrupt approves nothing.
func (session *Session) approveInteractively(classified *Classified, markContext bool) (approved, pending []*jsv.Object, err error) {
	approved, err = session.askForApprovals(classified, markContext)
	if err != nil && !errors.Is(err, errInterrupted) {
		return nil, nil, err
	}
	for _, finding := range classified.Review {
		if !slices.Contains(approved, finding) {
			pending = append(pending, finding)
		}
	}
	return approved, pending, combineApproved(approved)
}
