package depscan

// Severity, aliases and fixed releases of OSV records. A record is the summarized object the cache holds.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/servicecallsservice"
)

var databaseSeverityLevels = map[string]string{
	"CRITICAL": "critical", "HIGH": "high", "MODERATE": "medium", "MEDIUM": "medium", "LOW": "low",
}

var severityRank = map[string]int{"critical": 3, "high": 2, "medium": 1, "low": 0}

// levelForScore are the severity bands of the CVSS specification; "" for a score of zero or no score.
func levelForScore(score float64) string {
	switch {
	case score >= 9:
		return "critical"
	case score >= 7:
		return "high"
	case score >= 4:
		return "medium"
	case score >= 0.1:
		return "low"
	}
	return ""
}

// highestSeverity is the highest of the levels; "" when none is known.
func highestSeverity(levels []string) string {
	highest := ""
	for _, level := range levels {
		if level != "" && (highest == "" || severityRank[level] > severityRank[highest]) {
			highest = level
		}
	}
	return highest
}

func severityLevel(record *jsv.Object) string {
	declared := "undefined"
	if record.Has("databaseSeverity") {
		declared = finish.JSString(record.Get("databaseSeverity"))
	}
	if level, found := databaseSeverityLevels[jskit.ToUpperCase(declared)]; found {
		return level
	}
	entries, _ := record.Array("severity")
	var levels []string
	for _, item := range entries {
		entry, _ := item.(*jsv.Object)
		if entry == nil {
			continue
		}
		score, hasScore := entry.String("score")
		kind, hasKind := entry.String("type")
		if !hasScore || !hasKind {
			continue
		}
		if value, scored := cvssScore(kind, score); scored {
			level := levelForScore(value)
			if level == "" {
				level = "low"
			}
			levels = append(levels, level)
		}
	}
	return highestSeverity(levels)
}

func advisoryIDs(record *jsv.Object) []string {
	ids := []string{record.Str("id")}
	aliases, _ := record.Array("aliases")
	for _, item := range aliases {
		if alias, ok := item.(string); ok && jskit.Trim(alias) != "" {
			ids = append(ids, alias)
		}
	}
	return ids
}

// advisoryGroups joins the records that share an id or alias, even through an alias with no record of its own.
func advisoryGroups(records []*jsv.Object) [][]*jsv.Object {
	byID := map[string][]*jsv.Object{}
	for _, record := range records {
		for _, id := range advisoryIDs(record) {
			byID[id] = append(byID[id], record)
		}
	}
	takeGroup := func(first *jsv.Object) []*jsv.Object {
		members := []*jsv.Object{first}
		member := map[*jsv.Object]bool{first: true}
		for index := 0; index < len(members); index++ {
			for _, id := range advisoryIDs(members[index]) {
				matches, found := byID[id]
				if !found {
					continue
				}
				delete(byID, id)
				members = appendNewRecords(members, member, matches)
			}
		}
		return members
	}
	var groups [][]*jsv.Object
	for _, record := range records {
		if _, pending := byID[record.Str("id")]; !pending {
			continue
		}
		group := takeGroup(record)
		slices.SortStableFunc(group, func(left, right *jsv.Object) int {
			first, second := left.Str("id"), right.Str("id")
			if order := ghsaRank(second) - ghsaRank(first); order != 0 {
				return order
			}
			return jskit.LocaleCompare(first, second)
		})
		groups = append(groups, group)
	}
	slices.SortStableFunc(groups, func(left, right []*jsv.Object) int {
		return jskit.LocaleCompare(left[0].Str("id"), right[0].Str("id"))
	})
	return groups
}

// appendNewRecords adds the records that are not members yet, and marks them as members.
func appendNewRecords(members []*jsv.Object, member map[*jsv.Object]bool, records []*jsv.Object) []*jsv.Object {
	for _, record := range records {
		if !member[record] {
			member[record] = true
			members = append(members, record)
		}
	}
	return members
}

func ghsaRank(id string) int {
	if strings.HasPrefix(id, "GHSA-") {
		return 1
	}
	return 0
}

// semverValid is `semver.valid` of a JSON value: only a string can be a version.
func semverValid(value jsv.Value) (string, bool) {
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	return servicecallsservice.SemverVersion(text)
}

func semverCompare(left, right string) int {
	order, _ := servicecallsservice.SemverCompare(left, right)
	return order
}

type boundary struct{ kind, version string }

// timeline is one release range: its events in version order, and the limits that bound it.
type timeline struct {
	boundaries []boundary
	limits     []string
}

func readTimeline(value jsv.Value) (timeline, bool) {
	var result timeline
	record, _ := value.(*jsv.Object)
	if record == nil {
		return result, false
	}
	kind, _ := record.String("type")
	events, isList := record.Array("events")
	if (kind != "SEMVER" && kind != "ECOSYSTEM") || !isList {
		return result, false
	}
	for _, item := range events {
		event, _ := item.(*jsv.Object)
		if event == nil || event.Len() != 1 {
			return result, false
		}
		name, value := event.Members()[0].Key, event.Members()[0].Value
		version, isText := value.(string)
		switch name {
		case "limit":
			if _, valid := semverValid(value); version != "*" && !valid {
				return result, false
			}
			result.limits = append(result.limits, version)
		case "introduced", "fixed", "last_affected":
			if !isText {
				return result, false
			}
			if _, valid := semverValid(value); !valid && !(name == "introduced" && version == "0") {
				return result, false
			}
			result.boundaries = append(result.boundaries, boundary{name, version})
		default:
			return result, false
		}
	}
	has := func(kind string) bool {
		return slices.ContainsFunc(result.boundaries, func(entry boundary) bool { return entry.kind == kind })
	}
	if !has("introduced") || (has("fixed") && has("last_affected")) {
		return result, false
	}
	introduced := func(entry boundary) int {
		if entry.kind == "introduced" {
			return 1
		}
		return 0
	}
	zero := func(entry boundary) int {
		if entry.version == "0" {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(result.boundaries, func(left, right boundary) int {
		if left.version == "0" || right.version == "0" {
			return zero(right) - zero(left)
		}
		// A reintroduction at the same boundary keeps that release affected.
		if order := semverCompare(left.version, right.version); order != 0 {
			return order
		}
		return introduced(left) - introduced(right)
	})
	return result, true
}

// affects reads the timeline: limits bound it, last_affected includes its endpoint and fixed excludes it.
func (entry timeline) affects(candidate string) bool {
	if len(entry.limits) > 0 && !slices.ContainsFunc(entry.limits, func(limit string) bool {
		return limit == "*" || semverCompare(candidate, limit) < 0
	}) {
		return false
	}
	affected := false
	for _, event := range entry.boundaries {
		order := 1
		if event.version != "0" {
			order = semverCompare(candidate, event.version)
		}
		if order < 0 {
			break
		}
		if event.kind != "last_affected" || order > 0 {
			affected = event.kind == "introduced"
		}
	}
	return affected
}

// affectedEntries are the record's `affected` entries for one package of one ecosystem.
func affectedEntries(record *jsv.Object, name jsv.Value, ecosystem string) (entries []*jsv.Object, isList bool) {
	items, isList := record.Array("affected")
	wanted, isText := name.(string)
	for _, item := range items {
		entry, _ := item.(*jsv.Object)
		if entry == nil || !isText {
			continue
		}
		entryName, named := entry.String("name")
		entryEcosystem := "npm"
		if value := entry.Get("ecosystem"); !jsv.Nullish(value) {
			entryEcosystem = finish.JSString(value)
		}
		if named && entryName == wanted && entryEcosystem == ecosystem {
			entries = append(entries, entry)
		}
	}
	return entries, isList
}

// fixedVersion is the lowest release above installed that no range or listed version of any record holds; false when
// the records do not establish one.
func fixedVersion(records []*jsv.Object, name, installed jsv.Value, ecosystem string) (string, bool) {
	current, valid := semverValid(installed)
	if !valid {
		return "", false
	}
	var candidates []string
	seen := map[string]bool{}
	var timelines []timeline
	affectedVersions := map[string]bool{}
	var affected []*jsv.Object
	for _, record := range records {
		entries, isList := affectedEntries(record, name, ecosystem)
		if !isList || len(entries) == 0 {
			return "", false
		}
		affected = append(affected, entries...)
	}
	for _, entry := range affected {
		versions, hasVersions := entry.Array("versions")
		ranges, hasRanges := entry.Array("ranges")
		// Older cached records did not retain explicit affected versions.
		if !hasVersions || !hasRanges || (len(ranges) == 0 && len(versions) == 0) {
			return "", false
		}
		for _, version := range versions {
			normalized, valid := semverValid(version)
			if !valid {
				return "", false
			}
			affectedVersions[normalized] = true
		}
		// A commit timeline cannot be compared to release numbers, so a GIT-only advisory blocks upgrades.
		hasReleaseRange := slices.ContainsFunc(ranges, func(item jsv.Value) bool {
			kind := rangeKind(item)
			return kind == "SEMVER" || kind == "ECOSYSTEM"
		})
		for _, item := range ranges {
			if rangeKind(item) == "GIT" && hasReleaseRange {
				continue
			}
			read, ok := readTimeline(item)
			if !ok {
				return "", false
			}
			timelines = append(timelines, read)
			candidates = appendLaterFixes(candidates, seen, read, current)
		}
	}
	slices.SortStableFunc(candidates, semverCompare)
	for _, candidate := range candidates {
		canonical, _ := servicecallsservice.SemverVersion(candidate)
		if !affectedVersions[canonical] && !slices.ContainsFunc(timelines, func(entry timeline) bool { return entry.affects(candidate) }) {
			return candidate, true
		}
	}
	return "", false
}

// appendLaterFixes adds the versions after current that fix the range, skipping those already seen.
func appendLaterFixes(candidates []string, seen map[string]bool, read timeline, current string) []string {
	for _, event := range read.boundaries {
		if event.kind != "fixed" || semverCompare(event.version, current) <= 0 {
			continue
		}
		if candidate := jskit.Trim(event.version); !seen[candidate] {
			seen[candidate] = true
			candidates = append(candidates, candidate)
		}
	}
	return candidates
}

func rangeKind(value jsv.Value) string {
	record, _ := value.(*jsv.Object)
	if record == nil {
		return ""
	}
	kind, _ := record.String("type")
	return kind
}

// matchesInstalled re-checks a record's own affected data, so a finding is only confirmed when that data names the
// locked release or a release range that holds it.
func matchesInstalled(records []*jsv.Object, name, installed jsv.Value, ecosystem string) bool {
	current, valid := semverValid(installed)
	if !valid {
		return false
	}
	return slices.ContainsFunc(records, func(record *jsv.Object) bool {
		entries, _ := affectedEntries(record, name, ecosystem)
		return slices.ContainsFunc(entries, func(entry *jsv.Object) bool {
			versions, _ := entry.Array("versions")
			if slices.ContainsFunc(versions, func(listed jsv.Value) bool {
				normalized, valid := semverValid(listed)
				return valid && normalized == current
			}) {
				return true
			}
			ranges, _ := entry.Array("ranges")
			return slices.ContainsFunc(ranges, func(item jsv.Value) bool {
				read, ok := readTimeline(item)
				return ok && read.affects(current)
			})
		})
	})
}
