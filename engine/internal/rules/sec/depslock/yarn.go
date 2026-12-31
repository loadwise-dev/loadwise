package depslock

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

type yarnEntry struct {
	selectors []string
	// installDependencies leaves out peers, which an ancestor provides.
	dependencies, installDependencies []string
	version                           string
	// resolved is Classic's download address, resolution Berry's locator.
	resolved, resolution string
	line                 int
	unknownEdges         bool
}

var (
	yarnHeader     = pattern(`^\S.*:$`)
	yarnKey        = pattern(`^  \S`)
	yarnVersion    = pattern(`^  version:? "?([^"` + jsSpace + `]+)"?$`)
	yarnEdgeBlock  = regexp.MustCompile(`^  (?:dependencies|optionalDependencies|peerDependencies):$`)
	yarnEdge       = pattern(`^    "?([^"` + jsSpace + `:]+)"?:?\s+(?:"([^"]+)"|(\S+))$`)
	yarnResolved   = pattern(`^  resolved "?([^"` + jsSpace + `]+)"?$`)
	yarnResolution = pattern(`^  resolution: "?([^"` + jsSpace + `]+)"?$`)
	yarnMetadata   = regexp.MustCompile(`(?:^|[\n\r\x{2028}\x{2029}])__metadata:`)
)

func descriptor(name, versionRange string) string {
	return name + "@" + strings.TrimPrefix(versionRange, "npm:")
}

type selectorParts struct{ name, versionRange string }

func packageSelector(value string) (selectorParts, bool) {
	if value == "" {
		return selectorParts{}, false
	}
	_, first := utf8.DecodeRuneInString(value)
	boundary := strings.IndexByte(value[first:], '@')
	if boundary < 0 {
		return selectorParts{}, false
	}
	boundary += first
	return selectorParts{value[:boundary], value[boundary+1:]}, true
}

// splitSelectors is `split(/,(?=\s*"?@?[^@",\s]+@)/)`: Berry quotes a whole group, while Classic quotes single
// selectors, and a comma in a range or locator is not followed by a package descriptor. One pass, however many commas.
func splitSelectors(header string) []string {
	parts := []string{}
	start, stop := 0, 0
	for index := 0; index < len(header); index++ {
		if header[index] != ',' {
			continue
		}
		cursor := len(header) - len(jskit.TrimStart(header[index+1:]))
		if cursor < len(header) && header[cursor] == '"' {
			cursor++
		}
		if cursor < len(header) && header[cursor] == '@' {
			cursor++
		}
		// stop is the next character a name cannot hold; it only moves forward.
		if stop < cursor {
			stop = cursor
		}
		for stop < len(header) {
			character, width := utf8.DecodeRuneInString(header[stop:])
			if character == '@' || character == '"' || jskit.IsWhitespace(character) {
				break
			}
			stop += width
		}
		if stop > cursor && stop < len(header) && header[stop] == '@' {
			parts = append(parts, header[start:index])
			start = index + 1
		}
	}
	return append(parts, header[start:])
}

func (entry *yarnEntry) addEdge(line string, isPeer bool) {
	edge := yarnEdge.FindStringSubmatch(line)
	if edge == nil {
		entry.unknownEdges = true
		return
	}
	edgeDescriptor := descriptor(edge[1], edge[2]+edge[3])
	entry.dependencies = append(entry.dependencies, edgeDescriptor)
	if !isPeer {
		entry.installDependencies = append(entry.installDependencies, edgeDescriptor)
	}
}

func yarnEntries(content string) []*yarnEntry {
	found := []*yarnEntry{}
	var entry *yarnEntry
	readingEdges, readingPeers := false, false
	for index, line := range splitLines(content) {
		switch {
		case yarnHeader.MatchString(line) && !strings.HasPrefix(line, "#"):
			entry = &yarnEntry{line: index + 1}
			for _, part := range splitSelectors(line[:len(line)-1]) {
				entry.selectors = append(entry.selectors, strings.TrimSuffix(strings.TrimPrefix(jskit.Trim(part), `"`), `"`))
			}
			found = append(found, entry)
			readingEdges, readingPeers = false, false
		case entry != nil && yarnKey.MatchString(line):
			if version := yarnVersion.FindStringSubmatch(line); version != nil {
				entry.version = version[1]
			}
			if resolved := yarnResolved.FindStringSubmatch(line); resolved != nil {
				entry.resolved = resolved[1]
			}
			if resolution := yarnResolution.FindStringSubmatch(line); resolution != nil {
				entry.resolution = resolution[1]
			}
			readingEdges = yarnEdgeBlock.MatchString(line)
			readingPeers = line == "  peerDependencies:"
		case entry != nil && readingEdges && jskit.Trim(line) != "" && !strings.HasPrefix(jskit.TrimStart(line), "#"):
			entry.addEdge(line, readingPeers)
		}
	}
	return found
}

func reachable(roots []string, bySelector map[string]*yarnEntry) (map[*yarnEntry]bool, bool) {
	reached := map[*yarnEntry]bool{}
	pending := append([]string{}, roots...)
	complete := true
	for len(pending) > 0 {
		key := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entry := bySelector[key]
		if entry == nil {
			complete = false
			continue
		}
		if reached[entry] {
			continue
		}
		reached[entry] = true
		if entry.unknownEdges {
			complete = false
		}
		pending = append(pending, entry.dependencies...)
	}
	return reached, complete
}

func manifestSelectors(manifest any, fields ...string) []string {
	selectors := []string{}
	for _, fieldName := range fields {
		names, ranges := entries(member(manifest, fieldName))
		for index, name := range names {
			if versionRange, ok := ranges[index].(string); ok {
				selectors = append(selectors, descriptor(name, versionRange))
			}
		}
	}
	return selectors
}

type yarnTarget struct {
	name    string
	patched bool
	source  string
	// aliasOf is the package an `npm:` alias under a patch installs; its scope decides whether the entry is private.
	aliasOf string
}

// registryRange is what follows a name in a selector when it asks a registry: a version, range or tag. Everything else
// holds a protocol or a path.
func registryRange(versionRange string) bool {
	versionRange, _, _ = strings.Cut(versionRange, "::")
	return !strings.ContainsAny(versionRange, ":/")
}

func resolveYarnTarget(parsed selectorParts) (yarnTarget, bool) {
	if locator, patch := strings.CutPrefix(parsed.versionRange, "patch:"); patch {
		locator, _, _ = strings.Cut(locator, "#")
		if decoded, ok := jskit.DecodeURIComponent(locator); ok {
			locator = decoded
		}
		inner, ok := packageSelector(locator)
		if !ok {
			return yarnTarget{}, false
		}
		innerRange := strings.TrimPrefix(inner.versionRange, "npm:")
		asked, aliasOf := innerRange, ""
		if strings.HasPrefix(inner.versionRange, "npm:") {
			if alias, ok := packageSelector(innerRange); ok {
				aliasOf, asked = alias.name, alias.versionRange
			}
		}
		if !registryRange(asked) {
			return yarnTarget{}, false
		}
		return yarnTarget{name: inner.name, patched: true, source: descriptor(inner.name, innerRange), aliasOf: aliasOf}, true
	}
	versionRange, aliased := strings.CutPrefix(parsed.versionRange, "npm:")
	if aliased {
		if target, ok := packageSelector(versionRange); ok {
			return yarnTarget{name: target.name}, registryRange(target.versionRange)
		}
	}
	return yarnTarget{name: parsed.name}, registryRange(versionRange)
}

func registryTarget(entry *yarnEntry) (yarnTarget, bool) {
	if entry.version == "" {
		return yarnTarget{}, false
	}
	for _, selector := range entry.selectors {
		if parsed, ok := packageSelector(selector); ok {
			if target, resolved := resolveYarnTarget(parsed); resolved {
				return target, true
			}
		}
	}
	return yarnTarget{}, false
}

// yarnSource classifies an entry: target and ok are registryTarget's answer for it.
func (collected *collection) yarnSource(entry *yarnEntry, target yarnTarget, ok bool) source {
	// Berry's locator says what was installed, whatever the selectors asked for.
	address := entry.resolved
	if locator, parsed := packageSelector(entry.resolution); parsed && !strings.HasPrefix(locator.versionRange, "patch:") {
		release, parameters, _ := strings.Cut(locator.versionRange, "::")
		version, fromNpm := strings.CutPrefix(release, "npm:")
		if !fromNpm || !registryRange(version) {
			return referenceSource(release)
		}
		if query, err := url.ParseQuery(parameters); err == nil {
			address = query.Get("__archiveUrl")
		}
	}
	if !ok {
		return selectorSource(entry)
	}
	if collected.registries.privateScope(target.aliasOf) {
		return fromOutside
	}
	return collected.registries.addressSource(target.name, address)
}

// selectorSource classifies an entry no selector of which asks a registry.
func selectorSource(entry *yarnEntry) source {
	for _, selector := range entry.selectors {
		parsed, ok := packageSelector(selector)
		if !ok {
			continue
		}
		if locator, patch := strings.CutPrefix(parsed.versionRange, "patch:"); patch {
			locator, _, _ = strings.Cut(locator, "#")
			if decoded, valid := jskit.DecodeURIComponent(locator); valid {
				locator = decoded
			}
			if _, readable := packageSelector(locator); !readable {
				return fromUnresolved
			}
		}
		if referenceSource(parsed.versionRange) == fromOutside {
			return fromOutside
		}
	}
	return fromProject
}

func withoutNpmProtocol(selector string) string { return strings.Replace(selector, "@npm:", "@", 1) }

func (collected *collection) readYarn(request Request) error {
	var manifest any
	if len(request.Manifest) > 0 {
		parsed, err := jskit.JSONParseBytes(request.Manifest)
		if err != nil {
			return err
		}
		manifest = parsed
	}
	found := yarnEntries(request.Text)
	bySelector := map[string]*yarnEntry{}
	workspaceRoots := []string{}
	for _, entry := range found {
		for _, selector := range entry.selectors {
			parsed, ok := packageSelector(selector)
			if !ok {
				continue
			}
			bySelector[descriptor(parsed.name, parsed.versionRange)] = entry
			// A non-root workspace may introduce production edges absent from the root manifest.
			if strings.HasPrefix(parsed.versionRange, "workspace:") && parsed.versionRange != "workspace:." {
				workspaceRoots = append(workspaceRoots, descriptor(parsed.name, parsed.versionRange))
			}
		}
	}
	productionRoots := manifestSelectors(manifest, "dependencies", "optionalDependencies", "peerDependencies")
	devRoots := manifestSelectors(manifest, "devDependencies")
	declared := map[string]bool{}
	for _, selector := range append(append([]string{}, productionRoots...), devRoots...) {
		declared[selector] = true
	}
	production, complete := reachable(append(productionRoots, workspaceRoots...), bySelector)
	development, _ := reachable(devRoots, bySelector)
	// Classic lockfiles omit workspace declarations, so a root dev pin may also serve a workspace.
	if truthy(member(manifest, "workspaces")) && !yarnMetadata.MatchString(request.Text) {
		complete = false
	}
	patchSources := map[string]bool{}
	referenced := map[string]bool{}
	for selector := range declared {
		referenced[selector] = true
	}
	for _, entry := range found {
		if target, ok := registryTarget(entry); ok && target.source != "" {
			patchSources[target.source] = true
		}
		for _, dependency := range entry.installDependencies {
			referenced[dependency] = true
		}
	}
	for _, entry := range found {
		target, ok := registryTarget(entry)
		// An entry without a version pins nothing.
		if entry.version == "" || !collected.keeps(collected.yarnSource(entry, target, ok), entry.selectors[0]) {
			continue
		}
		// Berry keeps the unpatched base entry only as the patch's source; it is not installed unless something else
		// uses it.
		isSource, isUsed := false, false
		names := []string{}
		seen := map[string]bool{}
		for _, selector := range entry.selectors {
			isSource = isSource || patchSources[withoutNpmProtocol(selector)]
			isUsed = isUsed || referenced[withoutNpmProtocol(selector)]
			if parsed, ok := packageSelector(selector); ok && declared[descriptor(parsed.name, parsed.versionRange)] && !seen[parsed.name] {
				seen[parsed.name] = true
				names = append(names, parsed.name)
			}
		}
		if !target.patched && isSource && !isUsed {
			continue
		}
		added := pinned(target.name, entry.version, entry.line)
		added.Direct = len(names) > 0
		added.Dev = complete && development[entry] && !production[entry]
		if target.patched {
			added.Patched = &target.patched
		}
		for _, name := range names {
			added.Declarations = append(added.Declarations, declaration{Directory: request.Root, Name: name})
		}
		collected.add(added)
	}
	return nil
}
