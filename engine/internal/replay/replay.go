// Package replay returns the stored result of a `loadwise check` whose inputs have not changed, instead of scanning
// again.
//
// A result is stored under a key (the engine build, the working directory, the arguments, the environment and the
// terminal) together with a manifest of everything else the check read, which internal/observed recorded: per
// directory, the stamps of the files it used and whether the names it looked up exist, and the answers of the git
// queries it ran. A later check with the same key replays the result only if the whole manifest still matches.
//
// The one rule is that a stale result is never shown: a miss only costs the scan, a wrong hit hides a finding. So a
// check is not stored when anything it depended on cannot be pinned down: an option that writes files, uses the
// network or reads Git history; a file changed during the scan or too shortly before it for its time stamp to
// tell; a volume whose time stamps come from another clock; a child process that timed out. A stored result is
// not replayed on any mismatch, error or doubt.
package replay

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// enabledByDefault decides whether a check replays without being asked to. While it is false, only
// LOADWISE_REPLAY=1 turns replay on. Either way replay is off in CI, where a fresh checkout never matches and a
// restored cache folder is not the user's own, and with LOADWISE_NO_CACHE=1.
const enabledByDefault = false

const (
	optInVariable   = "LOADWISE_REPLAY"
	noCacheVariable = "LOADWISE_NO_CACHE"
	ciVariable      = "CI"
)

// buildServerVariables mark a build server that does not set CI: Azure Pipelines, Jenkins, TeamCity and AWS
// CodeBuild name only themselves.
var buildServerVariables = []string{"TF_BUILD", "JENKINS_URL", "TEAMCITY_VERSION", "CODEBUILD_BUILD_ID"}

const (
	// freshMargin is how long before the check's start a file must have last changed for its stamp to be trusted:
	// more than one tick of the clocks that stamp files. A later change of the same tick would leave the same stamp.
	freshMargin = 50 * time.Millisecond
	// coarseMargin is the margin on a file system that rounds its times to seconds.
	coarseMargin = 2 * time.Second
	// maxAge is how long a stored result is replayed. Every stamp can be fooled by something: a second write
	// through a memory map, a tool that puts a file's change time back, a mistake in what a manifest covers. The
	// limit bounds how long such a result is shown, at the cost of one scan a day.
	maxAge = 24 * time.Hour
	// clockTolerance is how far the wall clock may drift from the monotonic one during a check before it counts as
	// set by hand, which makes "changed after the start" undecidable.
	clockTolerance = 25 * time.Millisecond
)

// storeBudget is how long storing a result may keep the process from ending. A large project takes about a second;
// a result that is not stored only costs the next check its scan. The tests shorten it.
var storeBudget = 5 * time.Second

var errEntryTooLarge = fmt.Errorf("a result larger than %d bytes", maxEntryBytes)

// overBudget opens the note of a store that was given up; its work goes on and may still finish.
const overBudget = "storing took longer than"

// wouldExceedBudget opens the note of a store that was given up because it could not have ended in time (pace).
const wouldExceedBudget = "storing would take longer than"

// storableOptions are the check options whose output is a function of the files, the settings and the Git state a
// manifest covers. Any other option (one that writes a file, asks the network, reads Git history, watches, or one
// added later) keeps a check from being stored.
var storableOptions = []string{"--json", "--format", "--only", "--skip", "--fail-on", "--min-impact", "--config", "--ignore",
	"--include-contextual", "--all-findings", "--confidence", "--concurrency", "--baseline", "--report-unused-dismissals"}

// Check identifies one `loadwise check`.
type Check struct {
	Cwd string
	// Argv follows `loadwise`: "check" and its arguments.
	Argv        []string
	PackageRoot string
	// StdoutTTY and StderrTTY say whether the streams are terminals; StdoutColumns is the width of a terminal.
	StdoutTTY, StderrTTY bool
	StdoutColumns        int
	// Directory is the folder results are stored in, which no other user may be able to write to.
	Directory string
	// Trusted reports whether Directory still meets that rule; it is asked again once the folder exists.
	Trusted func() bool
	// Effects names the effects the caller repeats for a replayed result (observed.Did).
	Effects []string
}

// Stored is a replayed result.
type Stored struct {
	Outcome
	// Effects are what the check did besides printing, for the caller to do again.
	Effects []observed.Effect
}

// Attempt is one check that may be answered from the store, or stored once it has run.
type Attempt struct {
	check Check
	// directory is the folder the results are kept in: check.Directory, or the private folder that stands for it.
	directory     string
	key           [digestSize]byte
	started       time.Time
	stored        *Stored
	previousFacts []byte
	facts         []byte
	note          string
	// queries are the inputs of the git queries the check has run so far.
	queries followed
	// storing yields how storing went once that work has ended, which may be after Store gave up waiting for it.
	storing <-chan storing
	// timing says what the lookup and the store cost, for the engine's timings file.
	timing string
}

// Enabled reports whether checks replay in this environment.
func Enabled() bool {
	if os.Getenv(noCacheVariable) == "1" || inCI() {
		return false
	}
	return enabledByDefault || os.Getenv(optInVariable) == "1"
}

// inCI reports whether the check runs on a build server.
func inCI() bool {
	return os.Getenv(ciVariable) != "" || slices.ContainsFunc(buildServerVariables, func(variable string) bool {
		return os.Getenv(variable) != ""
	})
}

// Begin looks the check up in the store. When nothing is replayed it starts recording what the check reads, for
// Store. It returns nil when the check can be neither replayed nor stored.
func Begin(check Check) *Attempt {
	if !Enabled() || check.Directory == "" || !filepath.IsAbs(check.Directory) || !check.Trusted() {
		return nil
	}
	// A store inside the project could be shipped with it, and writing to it would change the project.
	if slices.ContainsFunc(projectFolders(check), func(folder string) bool { return inside(folder, check.Directory) }) {
		return nil
	}
	// The folder is made before the check runs: a check looks at the cache folders, and one that saw this folder
	// missing would be stored with that and never replayed, since storing it makes the folder.
	directory, err := prepare(check.Directory)
	if err != nil || !check.Trusted() {
		return nil
	}
	key, err := keyOf(check)
	if err != nil {
		return nil
	}
	attempt := &Attempt{check: check, directory: directory, key: key}
	attempt.stored, attempt.note = attempt.lookup()
	if attempt.stored == nil {
		attempt.started = time.Now()
		observed.Start()
		observed.Follow(attempt.queries.follow)
	}
	return attempt
}

// lookup is the stored result when everything it depends on is unchanged, else why it is not used.
func (attempt *Attempt) lookup() (*Stored, string) {
	began := time.Now()
	found, err := load(attempt.directory, attempt.key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "no result is stored for this check"
	}
	defer func() {
		attempt.timing = fmt.Sprintf("replay lookup %v", time.Since(began).Round(time.Microsecond))
		if found != nil {
			attempt.timing += fmt.Sprintf(" (%d folders, %d git queries)", len(found.manifest.directories), len(found.manifest.queries))
		}
	}()
	if err != nil {
		return nil, "the stored result cannot be used: " + err.Error()
	}
	// A result from the future was stored before the clock was set back, so its age cannot be told.
	if age := began.Sub(found.created); age < 0 || age > maxAge {
		os.Remove(entryFile(attempt.directory, attempt.key))
		return nil, fmt.Sprintf("the stored result is older than %v", maxAge)
	}
	for _, effect := range found.manifest.effects {
		if !slices.Contains(attempt.check.Effects, effect.Name) {
			return nil, "the stored result has an effect this engine does not repeat: " + effect.Name
		}
	}
	if what := found.manifest.changed(); what != "" {
		attempt.previousFacts = found.facts
		return nil, "changed since the stored result: " + what
	}
	// The newest use decides which results are kept; failing to say so only loses that order.
	now := time.Now()
	_ = os.Chtimes(entryFile(attempt.directory, attempt.key), now, now)
	return &Stored{Outcome: found.outcome, Effects: found.manifest.effects}, ""
}

// PreviousFacts returns read-only syntax facts from a result rejected on manifest
// comparison. The caller must independently validate them against current inputs.
func (attempt *Attempt) PreviousFacts() []byte {
	if attempt == nil {
		return nil
	}
	return attempt.previousFacts
}

// SetFacts snapshots optional facts before Store starts its asynchronous write.
// Only facts supplied by this check can enter the next result.
func (attempt *Attempt) SetFacts(facts []byte) {
	if attempt == nil || attempt.stored != nil || attempt.storing != nil {
		return
	}
	if len(facts) == 0 || len(facts) > maxFactsBytes {
		attempt.facts = nil
		return
	}
	attempt.facts = slices.Clone(facts)
}

// Stored is the result to replay, nil when the check has to run.
func (attempt *Attempt) Stored() *Stored {
	if attempt == nil {
		return nil
	}
	return attempt.stored
}

// Note says why the check was not replayed or, after Store, why its result was not stored; "" when it was, and
// for a nil attempt.
func (attempt *Attempt) Note() string {
	if attempt == nil {
		return ""
	}
	return attempt.note
}

// Timing says how long the lookup took and, after Store, the storing; "" for a nil attempt.
func (attempt *Attempt) Timing() string {
	if attempt == nil {
		return ""
	}
	return attempt.timing
}

// Cancel ends the recording of a check that produced no result to store.
func (attempt *Attempt) Cancel() {
	if attempt != nil && attempt.stored == nil {
		observed.Stop()
	}
}

// Store keeps the result of the check that ran since Begin, unless something it depended on cannot be pinned down.
// Call it after the result is printed: it reads every observed directory once.
func (attempt *Attempt) Store(outcome Outcome) {
	if attempt == nil || attempt.stored != nil {
		return
	}
	began := time.Now()
	// The result is printed and the process is about to end: a disk or a git that stalls must not hold it up. The
	// work goes on until the process ends, and an entry half written is a temporary file no check reads.
	finished := make(chan storing, 1)
	attempt.storing = finished
	go func() { finished <- attempt.storeRecorded(outcome) }()
	select {
	case done := <-finished:
		finished <- done
		attempt.note = done.note
		attempt.timing = fmt.Sprintf("replay store %v (%s)", time.Since(began).Round(time.Microsecond), done.steps)
	case <-time.After(storeBudget):
		attempt.note = fmt.Sprintf("the result was not stored: %s %v", overBudget, storeBudget)
		attempt.timing = "replay store given up"
	}
}

// storing is how an attempt to store went.
type storing struct {
	// note is why the result was not stored, "" when it was.
	note string
	// steps say what each step cost.
	steps string
}

// storeRecorded ends the recording and stores the result.
func (attempt *Attempt) storeRecorded(outcome Outcome) (done storing) {
	// The result is printed already: a panic would add a stack to it and change the exit code.
	defer func() {
		if recovered := recover(); recovered != nil {
			done.note = fmt.Sprintf("the result was not stored: %v", recovered)
		}
	}()
	began := time.Now()
	// Close and drain follow workers before Stop so model reads stay in record.Paths.
	followed := attempt.queries.finished()
	done = storing{steps: fmt.Sprintf("queries at work %v, ", time.Since(began).Round(time.Microsecond))}
	record := observed.Stop()
	if record == nil {
		return done
	}
	if err := attempt.store(record, followed, outcome, &done.steps); err != nil {
		done.note = "the result was not stored: " + err.Error()
	}
	done.steps += fmt.Sprintf("%d paths", len(record.Paths))
	return done
}

func (attempt *Attempt) store(record *observed.Record, followed map[string]*inputs, outcome Outcome, steps *string) error {
	if outcome.Code != 0 && outcome.Code != 1 {
		return fmt.Errorf("exit code %d", outcome.Code)
	}
	if option := unstorableOption(attempt.check.Argv); option != "" {
		return fmt.Errorf("the option %s", option)
	}
	if record.Taint != "" {
		return errors.New(record.Taint)
	}
	if len(record.Paths) > maxObservedPaths {
		return fmt.Errorf("%d observed paths", len(record.Paths))
	}
	// Skip the directory reads when even the report alone fills the entry.
	if len(outcome.Stdout) >= maxEntryBytes-len(outcome.Stderr) {
		return errEntryTooLarge
	}
	finished := time.Now()
	if drift := finished.Sub(attempt.started) - time.Duration(finished.UnixNano()-attempt.started.UnixNano()); drift.Abs() > clockTolerance {
		return errors.New("the system clock was set during the check")
	}
	queries, err := repeatableQueries(record, followed)
	*steps += fmt.Sprintf("queries %v, ", time.Since(finished).Round(time.Microsecond))
	if err != nil {
		return err
	}
	stamping := time.Now()
	built, err := attempt.manifestOf(record, &pace{began: finished, budget: storeBudget})
	*steps += fmt.Sprintf("folders %v, ", time.Since(stamping).Round(time.Microsecond))
	if err != nil {
		return err
	}
	built.queries, built.effects = queries, record.Effects
	writing := time.Now()
	defer func() { *steps += fmt.Sprintf("written %v, ", time.Since(writing).Round(time.Microsecond)) }()
	// The result is as old as the check's start: what it read may have changed any time since.
	content := (&entry{key: attempt.key, created: attempt.started, outcome: outcome, manifest: *built, facts: attempt.facts}).encode()
	if content == nil {
		return errEntryTooLarge
	}
	directory, err := prepare(attempt.check.Directory)
	if err != nil {
		return err
	}
	if !attempt.check.Trusted() {
		return errors.New("the store's folder is not private")
	}
	if err := save(directory, attempt.key, content); err != nil {
		return err
	}
	evict(directory, entryFile(directory, attempt.key))
	return nil
}

// manifestOf stamps everything the record names and refuses a record whose stamps cannot be trusted.
func (attempt *Attempt) manifestOf(record *observed.Record, speed *pace) (*manifest, error) {
	build := newBuilder()
	build.speed = speed
	for _, folder := range projectFolders(attempt.check) {
		if resolved, err := absolute(folder); err == nil {
			build.addZone(resolved)
		}
	}
	if err := build.observeAll(record.Paths); err != nil {
		return nil, err
	}
	build.follow()
	known := newFacts()
	parsed := build.parsed(record.Digested, known)
	build.follow()
	if build.err != nil {
		return nil, build.err
	}
	records := build.records()
	if err := build.digests(records, known); err != nil {
		return nil, err
	}
	if known.untimed != "" {
		return nil, fmt.Errorf("%s has no change time", known.untimed)
	}
	trustedBefore, err := known.trustedBefore(attempt.started)
	if err != nil {
		return nil, err
	}
	if err := unsettledDirectory(records, build.entered, known.own, trustedBefore); err != nil {
		return nil, err
	}
	return &manifest{directories: records, parsed: parsed}, nil
}

// unsettledDirectory refuses a directory whose own change time says that the check may not have seen it as it is
// now. A change time at or after its volume's trustedBefore is too late to trust.
//
// A quiet directory must not have changed at all: an entry created and removed again during the check leaves no
// other trace. Any other directory only has to lead to the same folders throughout. Swapping a folder for another
// renames it, which moves both its own change time and that of the directory holding it, so one of the two being
// old proves the folder was not swapped; the files and links named in it carry their own change times, and the
// names looked up in vain were compared with what the check was told.
func unsettledDirectory(records []directory, entered map[string][]string, own map[string]ownTime, trustedBefore map[string]int64) error {
	late := func(path string) bool {
		changed, known := own[path]
		return !known || changed.changedAt == 0 || changed.changedAt >= trustedBefore[changed.volume]
	}
	for index := range records {
		record := &records[index]
		if !late(record.path) {
			continue
		}
		if record.quiet {
			return fmt.Errorf("the folder %s changed during the check or just before it", record.path)
		}
		for _, folder := range entered[record.path] {
			if late(folder) {
				return fmt.Errorf("the folder %s and the folder holding it both changed during the check or just before it", folder)
			}
		}
	}
	return nil
}

// unstorableOption is the first option of a check that keeps it from being stored, "" when there is none.
func unstorableOption(argv []string) string {
	if len(argv) == 0 || argv[0] != "check" {
		return "(not a check)"
	}
	for _, argument := range argv[1:] {
		if argument == "--" {
			break
		}
		if !strings.HasPrefix(argument, "-") {
			continue
		}
		name, _, _ := strings.Cut(argument, "=")
		if !slices.Contains(storableOptions, name) {
			return name
		}
	}
	return ""
}

// projectFolders are the folders the check is about: the working directory and every existing folder an argument
// names. The folders a check lists below them are swept whole.
func projectFolders(check Check) []string {
	folders := []string{check.Cwd}
	for _, argument := range check.Argv {
		if strings.HasPrefix(argument, "-") || argument == "" {
			continue
		}
		folder := argument
		if !filepath.IsAbs(folder) {
			folder = filepath.Join(check.Cwd, folder)
		}
		if info, err := os.Stat(folder); err == nil && info.IsDir() {
			folders = append(folders, filepath.Clean(folder))
		}
	}
	return folders
}

// inside reports whether path is the folder or below it, by name; links are not resolved, so the store is refused
// only where it plainly lies in the project.
func inside(folder string, path string) bool {
	relative, err := filepath.Rel(folder, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(separator)) && filepath.IsLocal(relative)
}
