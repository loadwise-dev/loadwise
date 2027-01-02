package replay

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
)

const (
	separator = filepath.Separator
	// maxObservedPaths bounds the record of a check whose result is stored.
	maxObservedPaths = 400_000
	// maxLinkHops ends the resolution of links that point at each other.
	maxLinkHops = 40
	// maxQueries bounds the child processes a replay starts.
	maxQueries = 32
)

// unsweptFolders are never swept whole: Git rewrites its own files at will, and a package folder is covered by the
// files the check read in it.
var unsweptFolders = []string{".git", "node_modules"}

// draft is a directory record being built.
type draft struct {
	depth  depth
	names  map[string]struct{}
	absent map[string]struct{}
	// tree: a child process may read anything below, so every folder below is swept too.
	tree bool
	// scanned is the tree flag the directory's entries were last followed with.
	scanned, wasTree bool
	// unanswered: the check asked about a name that is absent now without this package seeing the answer, so the
	// name may have been there when it asked.
	unanswered bool
}

// resolution is where a directory path leads once every link on it is followed.
type resolution struct {
	real   string
	exists bool
	// missingIn is the real directory that lacks the next name of a path that does not exist.
	missingIn string
}

// state is what a path leads to once every link on it is followed.
type state uint8

const (
	stateMissing state = iota
	stateFile
	stateDirectory
)

// contradicts reports whether the disk no longer answers a question about a path as the check heard it.
func (found state) contradicts(kind observed.Kind) bool {
	return (kind&observed.Exists != 0 && found == stateMissing) ||
		(kind&observed.Missing != 0 && found != stateMissing) ||
		(kind&observed.IsFile != 0 && found != stateFile) ||
		(kind&observed.NotFile != 0 && found == stateFile) ||
		(kind&observed.IsDirectory != 0 && found != stateDirectory) ||
		(kind&observed.NotDirectory != 0 && found == stateDirectory)
}

// builder turns the paths a check observed into directory records. Each path is resolved one component at a time:
// every link on the way becomes an observed entry of the directory that holds it, and the final entry is recorded
// in its real directory, so a link that is later pointed elsewhere changes a stamp.
type builder struct {
	source   *disk
	zones    []string
	drafts   map[string]*draft
	resolved map[string]resolution
	// entered are the real directories a path of the check passed through, per real directory that holds them.
	entered map[string][]string
	pending []string
	err     error
	// speed ends a pass that cannot be over in time; nil lets it take as long as it needs.
	speed *pace
}

func newBuilder() *builder {
	return &builder{source: newDisk(), drafts: map[string]*draft{}, resolved: map[string]resolution{}, entered: map[string][]string{}}
}

func (build *builder) fail(err error) {
	if build.err == nil {
		build.err = err
	}
}

func (build *builder) draft(real string) *draft {
	record := build.drafts[real]
	if record == nil {
		record = &draft{names: map[string]struct{}{}, absent: map[string]struct{}{}}
		build.drafts[real] = record
	}
	return record
}

// absolute is a path of the record as a clean absolute path with the system's separators.
func absolute(path string) (string, error) {
	resolved := filepath.Clean(filepath.FromSlash(path))
	// Windows is asked only about a relative path: for each of the many paths of a check that costs too much.
	if !filepath.IsAbs(resolved) {
		var err error
		if resolved, err = filepath.Abs(resolved); err != nil {
			return "", err
		}
	}
	// One spelling per Windows drive, so that a folder has one record.
	if volume := filepath.VolumeName(resolved); len(volume) == 2 && volume[1] == ':' && volume != strings.ToUpper(volume) {
		resolved = strings.ToUpper(volume) + resolved[2:]
	}
	return resolved, nil
}

// addZone makes every folder the check lists below a directory a swept one.
func (build *builder) addZone(path string) {
	if resolved := build.directory(path, 0); resolved.exists && !isRoot(resolved.real) {
		build.zones = append(build.zones, resolved.real)
	}
}

func sameName(left string, right string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func (build *builder) inZone(real string) bool {
	for _, element := range strings.Split(real, string(separator)) {
		if slices.ContainsFunc(unsweptFolders, func(folder string) bool { return sameName(folder, element) }) {
			return false
		}
	}
	return build.inProject(real)
}

// inProject reports whether a real directory is a project folder or lies below one.
func (build *builder) inProject(real string) bool {
	for _, zone := range build.zones {
		if real == zone || (len(real) > len(zone) && real[len(zone)] == separator && sameName(real[:len(zone)], zone)) {
			return true
		}
	}
	return false
}

// directory resolves a directory path. The memo is by the path as given: the same links lead to the same place
// within one pass.
func (build *builder) directory(path string, hops int) resolution {
	if known, ok := build.resolved[path]; ok {
		return known
	}
	result := build.resolveDirectory(path, hops)
	build.resolved[path] = result
	return result
}

func (build *builder) resolveDirectory(path string, hops int) resolution {
	if isRoot(path) {
		return resolution{real: path, exists: true}
	}
	above, name := split(path)
	parent := build.directory(above, hops)
	if !parent.exists {
		return resolution{missingIn: parent.missingIn}
	}
	entry := build.named(parent.real, name)
	switch {
	case entry == nil:
		return resolution{missingIn: parent.real}
	case entry.stamp.kind == kindLink:
		target, ok := build.target(parent.real, entry.name, hops)
		if !ok {
			return resolution{}
		}
		return build.directory(target, hops+1)
	case entry.stamp.kind == kindDirectory:
		real := filepath.Join(parent.real, entry.name)
		build.entered[parent.real] = append(build.entered[parent.real], real)
		return resolution{real: real, exists: true}
	}
	// A file where a folder was expected: its stamp is recorded, and nothing lies below it.
	return resolution{}
}

// named records that the check depended on the entry of a real directory under a name, present or not, and returns
// the entry.
func (build *builder) named(real string, name string) *node {
	entry, err := build.source.lookup(real, name)
	if err != nil {
		build.fail(err)
		return nil
	}
	record := build.draft(real)
	if entry == nil {
		record.absent[name] = struct{}{}
		return nil
	}
	record.names[name] = struct{}{}
	return entry
}

// target is where the link in a real directory points, as an absolute path.
func (build *builder) target(real string, name string, hops int) (string, bool) {
	link := filepath.Join(real, name)
	if hops >= maxLinkHops {
		build.fail(unobservable(link, "follow"))
		return "", false
	}
	target, err := os.Readlink(link)
	if err != nil {
		build.fail(err)
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = real + string(separator) + target
	}
	return build.parentSteps(target, hops)
}

// parentSteps is a link's target without its "..", each taken as the system takes it: Unix follows the links before
// one first, so it leads to the parent of where they end, while Windows drops the pair by name. false: what is before
// a ".." is no folder, so the link leads nowhere.
func (build *builder) parentSteps(target string, hops int) (string, bool) {
	if runtime.GOOS == "windows" {
		return filepath.Clean(target), true
	}
	resolved := string(separator)
	for _, element := range strings.Split(target, string(separator)) {
		if element != ".." {
			resolved = filepath.Join(resolved, element)
			continue
		}
		before := build.directory(resolved, hops+1)
		if !before.exists {
			return "", false
		}
		resolved = filepath.Dir(before.real)
	}
	return resolved, true
}

// observe adds one observed path and returns what it leads to. A path that leads nowhere also returns the real
// directory that lacks its next name.
func (build *builder) observe(path string, kind observed.Kind, hops int) (found state, missingIn string) {
	if isRoot(path) {
		if kind&observed.Content != 0 {
			build.listed(path, kind&observed.Tree != 0)
		}
		return stateDirectory, ""
	}
	above, name := split(path)
	return build.observeIn(build.directory(above, hops), name, kind, hops)
}

// observeIn is observe for a name in a directory that is already resolved.
func (build *builder) observeIn(parent resolution, name string, kind observed.Kind, hops int) (found state, missingIn string) {
	if !parent.exists {
		return stateMissing, parent.missingIn
	}
	entry := build.named(parent.real, name)
	switch {
	case entry == nil:
		return stateMissing, parent.real
	case entry.stamp.kind == kindLink:
		target, ok := build.target(parent.real, entry.name, hops)
		if !ok {
			return stateMissing, ""
		}
		return build.observe(target, kind, hops+1)
	case entry.stamp.kind == kindDirectory:
		if kind&observed.Content != 0 {
			build.listed(filepath.Join(parent.real, entry.name), kind&observed.Tree != 0)
		}
		return stateDirectory, ""
	}
	return stateFile, ""
}

// question is what a check asked about one name of a folder, which it spelled as folder.
type question struct {
	folder string
	name   string
	kind   observed.Kind
}

// asked are the questions about the names in one real directory.
type asked struct {
	record    *draft
	questions []question
}

// observeAll adds every path of a record, and refuses a path the disk no longer describes as the check heard it.
// A check asks about tens of thousands of paths in a few thousand folders, so the paths are taken folder by folder:
// each folder is resolved once, and the names of different directories are looked up at the same time. Only what
// reaches beyond its own directory's record, such as a link or a folder to list, is left to one goroutine.
func (build *builder) observeAll(paths map[string]observed.Kind) error {
	folders, roots, err := byFolder(paths)
	if err != nil {
		return err
	}
	for path, kind := range roots {
		build.observe(path, kind, 0)
	}
	build.source.readAhead(maps.Keys(folders))
	directories := map[string]*asked{}
	var rest []question
	for folder, questions := range folders {
		parent := build.directory(folder, 0)
		if !parent.exists {
			rest = append(rest, questions...)
			continue
		}
		together := directories[parent.real]
		if together == nil {
			together = &asked{record: build.draft(parent.real)}
			directories[parent.real] = together
		}
		together.questions = append(together.questions, questions...)
	}
	build.speed.start(directories)
	left, err := build.lookAt(directories)
	if errors.Is(err, errHopeless) {
		return fmt.Errorf("%s %v", wouldExceedBudget, build.speed.budget)
	}
	if err != nil {
		return err
	}
	for _, one := range append(rest, left...) {
		found, missingIn := build.observeIn(build.directory(one.folder, 0), one.name, one.kind, 0)
		if build.err != nil {
			return build.err
		}
		if found.contradicts(one.kind) {
			return contradiction(one)
		}
		if found == stateMissing && one.kind&observed.Unanswered != 0 && missingIn != "" {
			build.draft(missingIn).unanswered = true
		}
	}
	return build.err
}

func contradiction(one question) error {
	return fmt.Errorf("%s is no longer what the check found there", filepath.Join(one.folder, one.name))
}

// byFolder is the paths of a record as questions about the names in their folders, and apart from those the roots,
// which no folder lists. Making 160,000 paths clean takes long enough to be shared out.
func byFolder(paths map[string]observed.Kind) (folders map[string][]question, roots map[string]observed.Kind, err error) {
	type path struct {
		name string
		kind observed.Kind
	}
	all := make([]path, 0, len(paths))
	for name, kind := range paths {
		all = append(all, path{name, kind})
	}
	workers := min(maxVerifyWorkers, runtime.GOMAXPROCS(0))
	grouped := make([]map[string][]question, workers)
	rooted := make([]map[string]observed.Kind, workers)
	failures := make([]error, workers)
	var group parallel.Group
	for worker := range workers {
		group.Go(func() {
			grouped[worker], rooted[worker] = map[string][]question{}, map[string]observed.Kind{}
			for _, one := range all[worker*len(all)/workers : (worker+1)*len(all)/workers] {
				clean, err := absolute(one.name)
				if err != nil {
					failures[worker] = err
					return
				}
				if isRoot(clean) {
					rooted[worker][clean] |= one.kind
					continue
				}
				folder, name := split(clean)
				grouped[worker][folder] = append(grouped[worker][folder], question{folder: folder, name: name, kind: one.kind})
			}
		})
	}
	group.Wait()
	if err := errors.Join(failures...); err != nil {
		return nil, nil, err
	}
	folders, roots = grouped[0], rooted[0]
	for worker := 1; worker < workers; worker++ {
		for folder, questions := range grouped[worker] {
			folders[folder] = append(folders[folder], questions...)
		}
		for root, kind := range rooted[worker] {
			roots[root] |= kind
		}
	}
	return folders, roots, nil
}

// lookAt records, several directories at a time, the questions whose answer is a plain entry of the directory:
// absent, a file, or a folder whose listing was not read. It returns the others.
func (build *builder) lookAt(directories map[string]*asked) (left []question, err error) {
	reals := slices.Collect(maps.Keys(directories))
	var next atomic.Int64
	var group parallel.Group
	var mutex sync.Mutex
	var failures []error
	for range min(maxVerifyWorkers, runtime.GOMAXPROCS(0), len(reals)) {
		group.Go(func() {
			var leftHere []question
			var failure error
			for failure == nil {
				index := int(next.Add(1)) - 1
				if index >= len(reals) {
					break
				}
				leftHere, failure = build.lookIn(reals[index], directories[reals[index]], leftHere)
				if failure == nil {
					failure = build.speed.answer(len(directories[reals[index]].questions))
				}
			}
			mutex.Lock()
			defer mutex.Unlock()
			left = append(left, leftHere...)
			failures = append(failures, failure)
		})
	}
	group.Wait()
	return left, errors.Join(failures...)
}

// lookIn is lookAt for one directory. Its record belongs to this call alone.
func (build *builder) lookIn(real string, together *asked, left []question) ([]question, error) {
	for _, one := range together.questions {
		entry, err := build.source.lookup(real, one.name)
		if err != nil {
			return left, err
		}
		var found state
		switch {
		case entry == nil:
			found = stateMissing
			together.record.absent[one.name] = struct{}{}
		case entry.stamp.kind == kindLink || (entry.stamp.kind == kindDirectory && one.kind&observed.Content != 0):
			left = append(left, one)
			continue
		case entry.stamp.kind == kindDirectory:
			found = stateDirectory
			together.record.names[one.name] = struct{}{}
		default:
			found = stateFile
			together.record.names[one.name] = struct{}{}
		}
		if found.contradicts(one.kind) {
			return left, contradiction(one)
		}
		if found == stateMissing && one.kind&observed.Unanswered != 0 {
			together.record.unanswered = true
		}
	}
	return left, nil
}

// listed records that the check read the listing of a real directory.
func (build *builder) listed(real string, tree bool) {
	record := build.draft(real)
	wanted := depthListed
	if tree || build.inZone(real) {
		wanted = depthSwept
	}
	record.depth = max(record.depth, wanted)
	record.tree = record.tree || tree
	if !record.scanned || (record.tree && !record.wasTree) {
		record.scanned, record.wasTree = true, record.tree
		build.pending = append(build.pending, real)
	}
}

// follow looks at the entries of each listed directory: a link's target decides what the check saw under that name,
// and below a tree every folder is listed in turn.
func (build *builder) follow() {
	for len(build.pending) > 0 && build.err == nil {
		real := build.pending[len(build.pending)-1]
		build.pending = build.pending[:len(build.pending)-1]
		list, err := build.source.list(real)
		if err != nil {
			build.fail(err)
			return
		}
		tree := build.drafts[real].tree
		for _, entry := range list.nodes {
			path := filepath.Join(real, entry.name)
			switch {
			case entry.stamp.kind == kindLink && tree:
				build.observe(path, observed.Entry|observed.Content|observed.Tree, 0)
			case entry.stamp.kind == kindLink:
				build.observe(path, observed.Entry, 0)
			case entry.stamp.kind == kindDirectory && tree:
				build.named(real, entry.name)
				build.listed(path, true)
			}
		}
	}
}

// records are the finished directory records, without digests.
func (build *builder) records() []directory {
	records := make([]directory, 0, len(build.drafts))
	for real, record := range build.drafts {
		finished := directory{path: real, depth: record.depth, names: sortedNames(record.names)}
		if record.depth == depthNames {
			finished.absent = sortedNames(record.absent)
		}
		finished.quiet = record.depth != depthNames || (record.unanswered && len(finished.absent) > 0) || build.inProject(real)
		records = append(records, finished)
	}
	sort.Slice(records, func(left, right int) bool { return records[left].path < records[right].path })
	return records
}

func sortedNames(names map[string]struct{}) []string {
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)
	return sorted
}

// parsed takes the files of observed.ParsedBy out of their directories' stamps and records their content instead.
func (build *builder) parsed(files []observed.Digested, known *facts) []parsedFile {
	var result []parsedFile
	seen := map[string]bool{}
	for _, file := range files {
		path, err := absolute(file.Path)
		if err != nil {
			build.fail(err)
			return nil
		}
		parent := build.directory(filepath.Dir(path), 0)
		name := filepath.Base(path)
		if seen[path+"\x00"+file.Digester+"\x00"+file.Option] || !parent.exists {
			continue
		}
		seen[path+"\x00"+file.Digester+"\x00"+file.Option] = true
		entry := build.named(parent.real, name)
		if entry == nil {
			continue
		}
		digester := observed.DigesterNamed(file.Digester)
		if entry.stamp.kind != kindFile || digester == nil {
			build.fail(unobservable(path, "parse"))
			return nil
		}
		content, ok := digester(path, file.Option)
		// The content belongs to the stamp only if the file did not change while it was read.
		again, err := newDisk().lookup(parent.real, name)
		if !ok || err != nil || again == nil || again.stamp != entry.stamp {
			build.fail(unobservable(path, "parse"))
			return nil
		}
		delete(build.drafts[parent.real].names, name)
		known.time(path, entry.stamp.device, entry.changedAt)
		result = append(result, parsedFile{directory: parent.real, name: entry.name, digester: file.Digester, option: file.Option,
			stamp: stampDigest(&entry.stamp), content: content})
	}
	return result
}

// repeatableQueries are the distinct queries a replay asks again, or an error when the record holds one that cannot
// be asked again. Such a query is replaced by its inputs when it has any (followed), which adds paths to the record.
func repeatableQueries(record *observed.Record, followed map[string]*inputs) ([]observed.Query, error) {
	var distinct []observed.Query
	probeGroups, probePaths := 0, 0
	answers := map[string][32]byte{}
	recorded := slices.Clone(record.Queries)
	for index := 0; index < len(recorded); index++ {
		query := recorded[index]
		command := "git " + strings.Join(query.Args, " ")
		if query.Failure != "" {
			return nil, fmt.Errorf("%s did not finish: %s", command, query.Failure)
		}
		if observed.RunnerNamed(query.Runner) == nil {
			return nil, fmt.Errorf("no runner named %s", query.Runner)
		}
		identity := identityOf(query)
		if known, seen := answers[identity]; seen {
			if known != query.Answer {
				return nil, fmt.Errorf("%s answered differently during the check", command)
			}
			continue
		}
		answers[identity] = query.Answer
		// Exact PATH probes read file entries without starting a process.
		if query.Runner == observed.MissingGitRunner {
			probeGroups++
			probePaths += len(query.Args)
		}
		if query.Runner == observed.MissingGitRunner || repeatableGit(query.Args) {
			distinct = append(distinct, query)
		} else {
			stand := followed[identity]
			if err := stand.standsFor(query); err != nil {
				return nil, err
			}
			for path, kind := range stand.paths {
				record.Paths[path] |= kind
			}
			recorded = append(recorded, stand.queries...)
		}
		if paths := len(record.Paths) + probePaths; paths > maxObservedPaths {
			return nil, fmt.Errorf("%d input paths", paths)
		}
	}
	if commands := len(distinct) - probeGroups; commands > maxQueries {
		return nil, fmt.Errorf("%d git queries", commands)
	}
	return distinct, nil
}

// repeatableGit reports whether a git command reads only the repository's location, settings, refs and index, which
// asking again covers in a few milliseconds. A command that walks the working tree or reads objects is not one:
// asking again would cost a scan's worth of time, and its inputs are files this package would not know of.
func repeatableGit(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "rev-parse", "config":
		return true
	case "ls-files":
		for _, argument := range args[1:] {
			if argument == "--" {
				return true
			}
			if !slices.Contains(indexOnlyListingOptions, argument) {
				return false
			}
		}
		return true
	}
	return false
}

// indexOnlyListingOptions are the `git ls-files` options that print index entries without looking at any file.
var indexOnlyListingOptions = []string{"-s", "--stage", "-v", "-z", "-c", "--cached"}

// digests fills in the digest of every record, in parallel, and reports the first failure.
func (build *builder) digests(records []directory, known *facts) error {
	var failure error
	var failed sync.Once
	parallel.For(len(records), maxVerifyWorkers, func(index int) {
		record := &records[index]
		digest, err := build.source.digestOf(record, known)
		if err != nil {
			failed.Do(func() { failure = fmt.Errorf("%s: %w", record.path, err) })
			return
		}
		record.digest = digest
	})
	return failure
}
