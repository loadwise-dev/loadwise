package editorserver

// The watches registered for a folder's project setting and inherited configs, and the one-time notice of a failed
// scan.

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const watchMethod = "workspace/didChangeWatchedFiles"

func newUUID() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		panic(err)
	}
	bytes[6], bytes[8] = bytes[6]&0x0f|0x40, bytes[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:])
}

type projectWatch struct {
	project      string
	pattern      any
	id           string
	acknowledged bool
}

type projectWatches struct {
	owners          []any
	current         map[any]*projectWatch
	unreleased      []*projectWatch
	stopped, closed bool
	connection      *connection
	logError        func(string)
}

func (p *projectWatches) register(id string, pattern any, done func(error)) {
	p.connection.request("client/registerCapability", map[string]any{"registrations": []any{map[string]any{
		"id": id, "method": watchMethod,
		"registerOptions": map[string]any{"watchers": []any{map[string]any{"globPattern": pattern}}},
	}}}, func(_ json.RawMessage, failure error) { done(failure) })
}

func (p *projectWatches) release(watched *projectWatch) {
	p.unreleased = slices.DeleteFunc(p.unreleased, func(other *projectWatch) bool { return other == watched })
	unregister := func(done func(error)) {
		p.connection.request("client/unregisterCapability", map[string]any{
			"unregisterations": []any{map[string]any{"id": watched.id, "method": watchMethod}},
		}, func(_ json.RawMessage, failure error) { done(failure) })
	}
	failed := func(failure error) {
		if p.closed {
			return
		}
		p.unreleased = append(p.unreleased, watched)
		p.logError("Could not release watch for " + watched.project + ": " + failure.Error())
	}
	unregister(func(failure error) {
		if failure == nil || p.closed {
			return
		}
		unregister(func(again error) {
			if again != nil {
				failed(again)
			}
		})
	})
}

func (p *projectWatches) retryReleases() {
	// Snapshot the set because a release may add itself back after an unsuccessful retry.
	for _, watched := range slices.Clone(p.unreleased) {
		p.release(watched)
	}
}

func (p *projectWatches) remove(owner any) {
	watched := p.current[owner]
	delete(p.current, owner)
	p.owners = slices.DeleteFunc(p.owners, func(other any) bool { return other == owner })
	if watched != nil && watched.acknowledged {
		p.release(watched)
	}
}

func (p *projectWatches) watch(owner any, watched *projectWatch, catchUp func()) {
	finish := func(failure error) {
		if failure != nil {
			if p.current[owner] != watched {
				return
			}
			delete(p.current, owner)
			p.owners = slices.DeleteFunc(p.owners, func(other any) bool { return other == owner })
			p.logError("Could not watch project " + watched.project + ": " + failure.Error())
			catchUp()
			return
		}
		if p.closed {
			return
		}
		if p.current[owner] != watched {
			p.release(watched)
			return
		}
		watched.acknowledged = true
		// The client could not deliver events for this path before the acknowledgement.
		catchUp()
	}
	p.register(watched.id, watched.pattern, func(failure error) {
		if failure != nil && p.current[owner] == watched {
			p.register(watched.id, watched.pattern, finish)
			return
		}
		finish(failure)
	})
}

// update watches project for owner; "" removes the watch.
func (p *projectWatches) update(owner any, project string, pattern any, catchUp func()) {
	if p.stopped {
		return
	}
	p.retryReleases()
	if current := p.current[owner]; current != nil && current.project == project {
		return
	}
	p.remove(owner)
	if project == "" {
		return
	}
	if p.current == nil {
		p.current = map[any]*projectWatch{}
	}
	watched := &projectWatch{project: project, pattern: pattern, id: newUUID()}
	p.current[owner] = watched
	p.owners = append(p.owners, owner)
	p.watch(owner, watched, catchUp)
}

func (p *projectWatches) stop() {
	p.stopped = true
	p.retryReleases()
	for _, owner := range slices.Clone(p.owners) {
		p.remove(owner)
	}
}

const (
	showOutputNotification = "loadwise/showOutput"
	showOutputTitle        = "Show Output"
	maxReasonLength        = 160
)

var (
	verdictNote  = regexp.MustCompile(`^\d+ findings? hidden by earlier review verdicts \(loadwise agent verdicts list\)$`)
	sentenceStop = regexp.MustCompile(`[.!?…]$`)
)

func isInformationalNote(line string) bool {
	return strings.HasPrefix(line, "Note: Checking ") && strings.Contains(line, "additional source file(s) outside the initial projects") ||
		strings.HasPrefix(line, "Note: dependency vulnerability checks need --online") ||
		strings.HasPrefix(line, "Note: no frontend sources") ||
		strings.HasPrefix(line, "Note: the project config in ") && strings.Contains(line, `does not set "allowJs"`)
}

func firstLine(note string) string {
	var lines []string
	for _, line := range jskit.SplitLines(note) {
		if line = jskit.Trim(line); line != "" && !verdictNote.MatchString(line) {
			lines = append(lines, line)
		}
	}
	line := "The checker reported incomplete coverage."
	if len(lines) > 0 {
		line = lines[0]
	}
	for _, candidate := range lines {
		if !isInformationalNote(candidate) {
			line = candidate
			break
		}
	}
	if strings.HasPrefix(line, "Note: no tsconfig.json or jsconfig.json in ") && jskit.Length(line) > maxReasonLength {
		if skipped := strings.LastIndex(line, "; skipped "); skipped >= 0 {
			summary := "No tsconfig.json or jsconfig.json found" + line[skipped:]
			if jskit.Length(summary) <= maxReasonLength {
				return summary
			}
		}
	}
	if jskit.Length(line) > maxReasonLength {
		line = sliceUnits(line, 0, maxReasonLength-1) + "…"
	}
	if sentenceStop.MatchString(line) {
		return line
	}
	return line + "."
}

// notifyScanFailure notifies once per folder until it recovers, plus a separate notice for incomplete coverage:
// failures otherwise reach only the output log.
func (s *server) notifyScanFailure(folder *folderState, coverageGap string) {
	key := fileKey(folder.root)
	already := s.notified
	if coverageGap != "" {
		already = s.gapNotified
	}
	if already[key] {
		return
	}
	already[key], s.notified[key] = true, true
	withAction := s.clientShowsOutput
	where := "The language server's log shows"
	actions := []any{}
	if withAction {
		where = "The Loadwise output shows"
		actions = append(actions, map[string]any{"title": showOutputTitle})
	}
	message := "Loadwise could not finish scanning " + folder.name + ". " + where + " why."
	if coverageGap != "" {
		message = "Loadwise could not finish scanning " + folder.name + " completely: " + firstLine(coverageGap) + " " + where + " more."
	}
	s.connection.request("window/showMessageRequest", map[string]any{"type": messageWarning, "message": message, "actions": actions},
		func(result json.RawMessage, failure error) {
			if failure != nil {
				// Retry on the next scan failure only if the warning itself was not delivered.
				delete(already, key)
				delete(s.notified, key)
				return
			}
			var picked struct {
				Title string `json:"title"`
			}
			if withAction && json.Unmarshal(result, &picked) == nil && picked.Title == showOutputTitle {
				_ = s.connection.send(map[string]any{"method": showOutputNotification})
			}
		})
}

func (s *server) resetNotice(root string) {
	delete(s.notified, fileKey(root))
	delete(s.gapNotified, fileKey(root))
}
