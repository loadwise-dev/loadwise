package fix

// Source snapshots: a fix whose proof rests on more sources than it edits is applied only while those are as the scan
// read them.

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const (
	snapshotByteLimit   = 8 * 1024 * 1024
	staleSourceSnapshot = "Project sources changed after the scan; rescan to review this fix"
)

var (
	sourceDigest      = regexp.MustCompile(`^[\da-f]{64}$`)
	projectSourceFile = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	projectConfigFile = regexp.MustCompile(`(?i)^(?:package\.json|(?:ts|js)config(?:[.-].*)?\.jsonc?)$|\.d\.[cm]?ts$`)
	// These edits only wrap a thrown literal in a built-in Error, or remove a proven `.only` from a direct test call.
	compatibleSnapshotRules = []string{"throw-non-error", "focused-test-committed"}
)

// sourceSnapshot is a parsed snapshot. valid is false for one that does not have the expected shape.
type sourceSnapshot struct {
	valid                 bool
	files                 []string
	hash                  string
	hasMembership         bool
	root, membershipsHash string
}

func usablePath(value any) (string, bool) {
	file, ok := value.(string)
	return file, ok && file != "" && !strings.Contains(file, "\x00")
}

func parseSnapshot(value jsv.Value) (snapshot sourceSnapshot) {
	object, _ := value.(*jsv.Object)
	if object == nil {
		return snapshot
	}
	files, _ := object.Array("files")
	snapshot.hash = object.Str("hash")
	snapshot.valid = len(files) > 0 && sourceDigest.MatchString(snapshot.hash)
	for _, item := range files {
		file, usable := usablePath(item)
		snapshot.valid = snapshot.valid && usable
		snapshot.files = append(snapshot.files, file)
	}
	if !object.Has("membership") {
		return snapshot
	}
	snapshot.hasMembership = true
	membership := object.Object("membership")
	if membership == nil {
		snapshot.valid = false
		return snapshot
	}
	root, usable := usablePath(membership.Get("root"))
	snapshot.root, snapshot.membershipsHash = root, membership.Str("hash")
	snapshot.valid = snapshot.valid && usable && sourceDigest.MatchString(snapshot.membershipsHash)
	return snapshot
}

// snapshotReader reads a source of at most maximumBytes without its byte order mark; ok is false for any other.
type snapshotReader func(file string, maximumBytes int64) (text string, ok bool, err error)

// matches is true while every source of the snapshot, and the list of project files, are as the scan read them.
func (snapshot sourceSnapshot) matches(access *fixwrite.ProjectAccess, read snapshotReader) bool {
	if !snapshot.valid {
		return false
	}
	if snapshot.hasMembership {
		root, err := access.ResolveDirectory(snapshot.root)
		if err != nil {
			return false
		}
		// A new session, since the files may have changed since any earlier one read them.
		hash, listed := coreresource2.ProjectMembershipHash(engine.NewSession().FS(), root)
		if !listed || hash != snapshot.membershipsHash {
			return false
		}
	}
	remaining := int64(snapshotByteLimit)
	texts := make([]string, 0, len(snapshot.files))
	for _, file := range snapshot.files {
		text, ok, err := read(file, remaining)
		if remaining -= int64(len(text)); err != nil || !ok || remaining < 0 {
			return false
		}
		texts = append(texts, text)
	}
	return coreresource2.SourceHash(texts) == snapshot.hash
}

func isProjectConfiguration(file string) bool {
	return projectConfigFile.MatchString(filepath.Base(file))
}

// affectsSnapshot is true when the change alters what the snapshot was taken of.
func (r *run) affectsSnapshot(change edit.Change, snapshot sourceSnapshot) (bool, error) {
	file, err := r.targetKey(change.File)
	if err != nil {
		return false, err
	}
	for _, source := range snapshot.files {
		key, err := r.targetKey(source)
		if err != nil || key == file {
			return true, err
		}
	}
	if !snapshot.hasMembership {
		return false, nil
	}
	root, err := r.targetKey(snapshot.root)
	if err != nil || !system.IsPathInsideOrEqual(root, file) {
		return false, err
	}
	return isProjectConfiguration(file) || change.Create && projectSourceFile.MatchString(file), nil
}

func (r *run) anyAffects(candidates []*Candidate, snapshot sourceSnapshot, spared func(*Candidate) bool) (bool, error) {
	for _, candidate := range candidates {
		if spared(candidate) {
			continue
		}
		for _, change := range candidate.Changes {
			if affects, err := r.affectsSnapshot(change, snapshot); err != nil || affects {
				return affects, err
			}
		}
	}
	return false, nil
}

// validateSourceSnapshots stops the run when a reviewed proof no longer holds, or when another selected edit changes
// the sources it rests on.
func (r *run) validateSourceSnapshots(candidates []*Candidate) error {
	proofOf := func(candidate *Candidate) (value jsv.Value, text, compatible string) {
		value = candidate.Finding.Object("fix").Get("sourceSnapshot")
		if jsv.IsUndefined(value) {
			return value, "", ""
		}
		text = jsv.MustStringify(value, 0)
		if slices.Contains(compatibleSnapshotRules, candidate.Finding.Str("ruleId")) {
			compatible = text
		}
		return value, text, compatible
	}
	matching, settled := map[string]bool{}, map[string]bool{}
	for _, candidate := range candidates {
		value, text, compatible := proofOf(candidate)
		if text == "" || !jsv.Truthy(value) {
			continue
		}
		// Edits that are compatible under one proof exclude exactly the same others.
		if compatible != "" && settled[compatible] {
			continue
		}
		snapshot := parseSnapshot(value)
		if !matching[text] && !snapshot.matches(r.access, r.access.ReadSnapshotText) {
			return fixwrite.UsageError("#" + candidate.ID() + ": " + staleSourceSnapshot + ". No files changed.")
		}
		matching[text] = true
		conflicts, err := r.anyAffects(candidates, snapshot, func(other *Candidate) bool {
			if other == candidate {
				return true
			}
			_, _, theirs := proofOf(other)
			return compatible != "" && theirs == compatible
		})
		if err != nil {
			return err
		}
		if conflicts {
			return fixwrite.UsageError("#" + candidate.ID() +
				": another selected edit changes its project sources. No files changed. Select one edit and rescan.")
		}
		if compatible != "" {
			settled[compatible] = true
		}
	}
	return nil
}
