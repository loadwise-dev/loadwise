// Package depscan is the known-vulnerability check of a lockfile against the OSV database (lib/security/deps). Network
// access is opt-in: only --online reaches it.
package depscan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	ruleID          = "dependency-known-vulnerability"
	devOnlyReason   = "development-only dependency"
	advisoryBaseURL = "https://osv.dev/vulnerability/"
)

// Options are the settings of this machine that the lookup reads. Only tests set CacheDirectory and Now.
type Options struct {
	Getenv    func(string) string
	LookupEnv func(string) (string, bool)
	// CacheDirectory replaces the operating system's cache folder, which a loopback service never uses.
	CacheDirectory string
	Now            func() time.Time
}

func (options Options) withDefaults() Options {
	if options.Getenv == nil {
		options.Getenv = os.Getenv
	}
	if options.LookupEnv == nil {
		options.LookupEnv = os.LookupEnv
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	return options
}

func (options Options) now() time.Time { return options.Now() }

// Scan finds the lockfile at or above directory (absolute) and reports one finding per package@version with known
// vulnerabilities. The notes it printed come back with a failure too. Ending ctx ends the requests.
func Scan(ctx context.Context, options Options, directory string) (report *jsv.Object, printed string, err error) {
	options = options.withDefaults()
	// The service is asked, so a result is never stored for replay.
	observed.Taint("the dependency lookup asked for advisories")
	sink := &notes{}
	report, err = scan(ctx, options, directory, sink)
	return report, sink.text.String(), err
}

func scan(ctx context.Context, options Options, directory string, sink *notes) (*jsv.Object, error) {
	location, found := findLockfile(directory)
	if !found {
		return nil, errors.New("No package-lock.json, npm-shrinkwrap.json, pnpm-lock.yaml, yarn.lock, deno.lock, bun.lock or Cargo.lock found in " +
			directory + " or above it.")
	}
	pinned, err := readLockfilePackages(location, directory, options.Getenv, sink)
	if err != nil {
		return nil, err
	}
	identities := make([]queried, len(pinned.packages))
	for index, entry := range pinned.packages {
		identities[index] = queried{entry.name, entry.version, entry.ecosystem}
	}
	noteExtraCertificates(options.Getenv, sink)
	vulnerable, err := findVulnerabilities(ctx, options, identities)
	if err != nil {
		return nil, err
	}
	locate := manifestLocator(filepath.Dir(location.filename))
	var findings []*jsv.Object
	for index, entry := range pinned.packages {
		if records, ok := vulnerable[identities[index].key()]; ok {
			findings = append(findings, buildFinding(entry, records, location, locate))
		}
	}
	slices.SortStableFunc(findings, func(left, right *jsv.Object) int {
		if order := jskit.LocaleCompare(left.Str("file"), right.Str("file")); order != 0 {
			return order
		}
		first, _ := left.Number("line")
		second, _ := right.Number("line")
		return int(first - second)
	})
	listed := make([]any, len(findings))
	for index, finding := range findings {
		listed[index] = finding
	}
	coverage := jsv.NewObject(jsv.Member{Key: "lockfile", Value: location.filename},
		jsv.Member{Key: "manager", Value: location.Manager}, jsv.Member{Key: "skippedIdentities", Value: float64(pinned.skipped)})
	if pinned.onPurpose > 0 {
		coverage.Set("skippedOnPurpose", float64(pinned.onPurpose))
	}
	return jsv.NewObject(jsv.Member{Key: "scannedFiles", Value: float64(1)},
		jsv.Member{Key: "scannedPackages", Value: float64(len(pinned.packages))},
		jsv.Member{Key: "dependencyCoverage", Value: coverage}, jsv.Member{Key: "findings", Value: listed}), nil
}

var installCommands = map[string]string{"npm": "npm install", "pnpm": "pnpm add", "yarn": "yarn add"}

func overrideHint(manager, name, fixed string) string {
	switch manager {
	case "pnpm":
		return `add "pnpm": { "overrides": { "` + name + `": "` + fixed + `" } } to package.json, then run pnpm install`
	case "yarn":
		return `add "resolutions": { "` + name + `": "` + fixed + `" } to package.json, then run yarn install`
	}
	return `add "overrides": { "` + name + `": "` + fixed + `" } to package.json, then run npm install`
}

func unique(values []string) []string {
	var kept []string
	for _, value := range values {
		if !slices.Contains(kept, value) {
			kept = append(kept, value)
		}
	}
	return kept
}

func fixAdvice(entry lockPackage, aliases []string, fixed string, hasFix bool, location lockfile) string {
	name := finish.JSString(entry.name)
	if entry.reachability == "unknown" {
		recommendation := "Review the advisory and the lockfile before replacing or removing the package."
		if hasFix && fixed != "" {
			recommendation = "Review whether to update " + name + " to the fixed release " + fixed + "."
		}
		return "Production reachability is unknown. " + recommendation
	}
	if entry.patched {
		return "Patched via Yarn patch: protocol; confirm whether the local patch already remediates this advisory before replacing or updating the dependency."
	}
	if !hasFix || fixed == "" {
		return "The advisory records do not establish a fixed version; review the advisories, or replace or remove the package."
	}
	owner := func(directory string) string {
		if relative := system.RelativePosix(filepath.Dir(location.filename), directory); relative != "" {
			return relative
		}
		return "."
	}
	owners := make([]string, len(entry.declarations))
	for index, declared := range entry.declarations {
		owners[index] = owner(declared.directory)
	}
	owners = unique(owners)
	scope := ""
	if slices.ContainsFunc(owners, func(directory string) bool { return directory != "." }) {
		scope = " Declaring project directories: " + strings.Join(owners, ", ") + "."
	}
	if len(aliases) > 0 && len(owners) > 1 {
		keys := make([]string, len(entry.declarations))
		for index, declared := range entry.declarations {
			keys[index] = owner(declared.directory) + "/package.json (" + declared.name + ")"
		}
		return "Update the declarations resolving to " + name + "@" + fixed + " in " + strings.Join(unique(keys), ", ") + "."
	}
	if len(aliases) > 0 {
		return "Review the npm alias " + strings.Join(aliases, ", ") + " and update its registry target to " + name + "@" + fixed + "." + scope
	}
	if scope != "" {
		return "Update the declaration of " + name + " to " + fixed + " in each listed project." + scope
	}
	if entry.direct {
		return "Fix: " + installCommands[location.Manager] + " " + name + "@" + fixed
	}
	return "Fix: transitive dependency; " + overrideHint(location.Manager, name, fixed)
}

// dependencyChain lists a trace from the manifest's own dependency down to the copy.
func dependencyChain(trace *pathTrace) []string {
	var chain []string
	for current := trace; current != nil; current = current.previous {
		chain = append(chain, current.identity)
	}
	slices.Reverse(chain)
	return chain
}

type ratedAdvisory struct {
	id, severity string
	record       *jsv.Object
	confirmed    bool
}

func severityOr(severity, fallback string) string {
	if severity == "" {
		return fallback
	}
	return severity
}

func buildFinding(entry lockPackage, records []*jsv.Object, location lockfile,
	locate func([]declaration) (manifestPlace, bool)) *jsv.Object {
	var advisories, confirmed []ratedAdvisory
	for _, group := range advisoryGroups(records) {
		levels := make([]string, len(group))
		for index, record := range group {
			levels[index] = severityLevel(record)
		}
		// A locked release inside this alias group's own affected data is a known vulnerability, not a guess.
		advisory := ratedAdvisory{id: group[0].Str("id"), severity: highestSeverity(levels), record: group[0],
			confirmed: matchesInstalled(group, entry.name, entry.version, entry.ecosystem)}
		advisories = append(advisories, advisory)
		if advisory.confirmed {
			confirmed = append(confirmed, advisory)
		}
	}
	// A confirmed finding takes its severity and impact only from the advisories that confirm it.
	rated := advisories
	if len(confirmed) > 0 {
		rated = confirmed
	}
	var severities, impacts []string
	for _, advisory := range rated {
		severities = append(severities, advisory.severity)
		impacts = append(impacts, severityOr(advisory.severity, "medium"))
	}
	severity, impact := highestSeverity(severities), highestSeverity(impacts)
	partly := len(confirmed) > 0 && len(confirmed) < len(advisories)
	fixed, hasFix := fixedVersion(records, entry.name, entry.version, entry.ecosystem)
	var aliases []string
	for _, declared := range entry.declarations {
		if name, isText := entry.name.(string); (!isText || declared.name != name) && !slices.Contains(aliases, declared.name) {
			aliases = append(aliases, declared.name)
		}
	}
	file, line := location.filename, entry.line
	if entry.direct {
		if place, found := locate(entry.declarations); found {
			file, line = place.file, float64(place.line)
		}
	}
	ids := make([]string, len(advisories))
	for index, advisory := range advisories {
		ids[index] = advisory.id
	}
	noun, certainty := "vulnerabilities", "known"
	if len(advisories) == 1 {
		noun = "vulnerability"
	}
	if partly {
		certainty = "confirmed"
	}
	message := fmt.Sprintf("%s@%s has %d known %s (%s), highest %s severity %s. %s", finish.JSString(entry.name),
		finish.JSString(entry.version), len(advisories), noun, strings.Join(ids, ", "), certainty,
		severityOr(severity, "unknown"), fixAdvice(entry, aliases, fixed, hasFix, location))
	details := jsv.NewObject()
	for _, member := range []jsv.Member{{Key: "name", Value: entry.name}, {Key: "version", Value: entry.version},
		{Key: "direct", Value: entry.direct}, {Key: "dev", Value: entry.dev}} {
		if !jsv.IsUndefined(member.Value) {
			details.Set(member.Key, member.Value)
		}
	}
	if entry.ecosystem != "npm" {
		details.Set("ecosystem", entry.ecosystem)
	}
	if entry.reachability != "" {
		details.Set("productionReachability", entry.reachability)
	}
	if entry.patched {
		details.Set("patched", true)
	}
	if len(aliases) > 0 {
		details.Set("aliases", jskit.AnyItems(aliases))
	}
	listed := make([]any, len(advisories))
	for index, advisory := range advisories {
		item := jsv.NewObject(jsv.Member{Key: "id", Value: advisory.id},
			jsv.Member{Key: "severity", Value: severityOr(advisory.severity, "unknown")})
		if advisory.record.Has("summary") {
			item.Set("summary", advisory.record.Get("summary"))
		}
		item.Set("url", advisoryBaseURL+advisory.id)
		listed[index] = item
	}
	finding := jsv.NewObject(jsv.Member{Key: "file", Value: file}, jsv.Member{Key: "line", Value: line},
		jsv.Member{Key: "column", Value: float64(1)}, jsv.Member{Key: "ruleId", Value: ruleID},
		jsv.Member{Key: "message", Value: message}, jsv.Member{Key: "severity", Value: severityOr(severity, "unknown")})
	if impact != "" {
		finding.Set("impactLevel", impact)
	}
	finding.Set("package", details)
	if hasFix {
		finding.Set("fixedVersion", fixed)
	}
	finding.Set("advisories", listed)
	// A confirmed finding stays in the default output; an unreadable version or range leaves it hidden.
	if len(confirmed) > 0 {
		finding.Set("confidence", "confirmed")
		reason := "The locked version " + finish.JSString(entry.version) + " is inside the advisory's affected versions."
		if partly {
			names := make([]string, len(confirmed))
			for index, advisory := range confirmed {
				names[index] = advisory.id
			}
			reason = "The locked version " + finish.JSString(entry.version) + " is inside the affected versions of " +
				strings.Join(names, ", ") + "; the other advisories do not establish it."
		}
		finding.Set("confidenceReason", reason)
	}
	if len(entry.traces) > 0 {
		paths := make([]string, len(entry.traces))
		listedPaths := make([]any, len(entry.traces))
		for index, trace := range entry.traces {
			chain := dependencyChain(trace)
			paths[index] = trace.project + ": " + strings.Join(chain, " → ")
			listedPaths[index] = jsv.NewObject(jsv.Member{Key: "project", Value: trace.project},
				jsv.Member{Key: "location", Value: trace.location}, jsv.Member{Key: "dependencies", Value: jskit.AnyItems(chain)})
		}
		finding.Set("message", message+" Dependency paths: "+strings.Join(paths, "; ")+".")
		details.Set("dependencyPaths", listedPaths)
	}
	var reasons []string
	if entry.dev {
		reasons = append(reasons, devOnlyReason)
	}
	if entry.patched {
		reasons = append(reasons, "patched via Yarn patch: protocol")
	}
	if len(reasons) > 0 {
		finding.Set("contextualReason", strings.Join(reasons, "; "))
	}
	return finding
}
