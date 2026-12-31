package depslock

// A minimal reader for the block-style YAML of a pnpm lockfile: nested maps with plain or quoted keys, plus inline
// flow maps (`{ k: v }`).

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

type yamlNode struct {
	children *jskit.Map[string, *yamlNode]
	indent   int
	line     int
	value    *string
}

func newYamlNode(indent, line int, value *string) *yamlNode {
	return &yamlNode{children: jskit.NewMap[string, *yamlNode](), indent: indent, line: line, value: value}
}

// child is `node?.children.get(key)`.
func (node *yamlNode) child(key string) *yamlNode {
	if node == nil {
		return nil
	}
	found, _ := node.children.Get(key)
	return found
}

func (node *yamlNode) each(visit func(key string, child *yamlNode)) {
	if node != nil {
		node.children.Each(visit)
	}
}

var (
	yamlKey       = pattern(`^(?:'((?:[^']|'')*)'\s*|"((?:[^"\\]|\\[^\n\r\x{2028}\x{2029}])*)"\s*|(.*?)):(?:\s(.*))?$`)
	flowQuotedKey = pattern(`^\s*(?:'(?:[^']|'')*'|"(?:[^"\\]|\\[^\n\r\x{2028}\x{2029}])*")\s*:`)
	yamlComment   = pattern(`\s#`)
)

func unquote(value string) string {
	if len(value) >= 2 && (value[0] == '\'' || value[0] == '"') && value[len(value)-1] == value[0] &&
		!strings.ContainsAny(value[1:len(value)-1], "\n\r\u2028\u2029") {
		return value[1 : len(value)-1]
	}
	return value
}

func unquoted(value string) *string {
	if value == "" {
		return nil
	}
	result := unquote(value)
	return &result
}

func isFlowMap(value string) bool {
	return strings.HasPrefix(value, "{") && strings.HasSuffix(value, "}")
}

func splitFlowEntries(content string) []string {
	parts := []string{}
	start, depth := 0, 0
	var quote byte
	for index := 0; index < len(content); index++ {
		character := content[index]
		if quote != 0 {
			if character == '\\' && quote == '"' {
				index++
			} else if character == quote {
				quote = 0
			}
			continue
		}
		switch character {
		case '\'', '"':
			quote = character
		case '{', '[':
			depth++
		case '}', ']':
			depth = max(0, depth-1)
		case ',':
			if depth == 0 {
				parts = append(parts, content[start:index])
				start = index + 1
			}
		}
	}
	return append(parts, content[start:])
}

func populateFlowMap(node *yamlNode, rawValue string, indent, line, depth int) error {
	if depth > maxFlowDepth {
		return errors.New("The pnpm lockfile nests inline maps too deeply to read; its packages were not checked.")
	}
	inner := jskit.Trim(rawValue[1 : len(rawValue)-1])
	if inner == "" {
		return nil
	}
	for _, part := range splitFlowEntries(inner) {
		colon := strings.IndexByte(part, ':')
		if quoted := flowQuotedKey.FindString(part); quoted != "" {
			colon = len(quoted) - 1
		}
		if colon == -1 {
			continue
		}
		key := unquote(jskit.Trim(part[:colon]))
		value := jskit.Trim(part[colon+1:])
		if key == "" {
			continue
		}
		child := newYamlNode(indent+2, line, unquoted(value))
		if isFlowMap(value) {
			if err := populateFlowMap(child, value, indent+2, line, depth+1); err != nil {
				return err
			}
		}
		node.children.Set(key, child)
	}
	return nil
}

func parseYamlMaps(content string) (*yamlNode, error) {
	root := newYamlNode(-1, 0, nil)
	stack := []*yamlNode{root}
	for index, line := range splitLines(content) {
		trimmed := jskit.TrimStart(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "- ") || !strings.Contains(line, ":") {
			continue
		}
		match := yamlKey.FindStringSubmatchIndex(trimmed)
		if match == nil {
			continue
		}
		group := func(number int) (string, bool) {
			if match[2*number] < 0 {
				return "", false
			}
			return trimmed[match[2*number]:match[2*number+1]], true
		}
		// Every space JavaScript trims is one UTF-16 unit, so runes count the indent.
		indent := utf8.RuneCountInString(line[:len(line)-len(trimmed)])
		key, found := group(1)
		if found {
			key = strings.ReplaceAll(key, "''", "'")
		} else if key, found = group(2); !found {
			key, _ = group(3)
		}
		rawValue, _ := group(4)
		rawValue = jskit.TrimStart(rawValue)
		if comment := yamlComment.FindStringIndex(rawValue); comment != nil {
			rawValue = rawValue[:comment[0]]
		}
		rawValue = jskit.TrimEnd(rawValue)
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		node := newYamlNode(indent, index+1, unquoted(rawValue))
		if rawValue != "" && isFlowMap(rawValue) {
			if err := populateFlowMap(node, rawValue, indent, index+1, 0); err != nil {
				return nil, err
			}
		}
		stack[len(stack)-1].children.Set(jskit.Trim(key), node)
		stack = append(stack, node)
	}
	return root, nil
}

// 'name@1.2.3(peer@4.5.6)', '/name@1.2.3' and the older '/name/1.2.3_peer' all name one package version.
var pnpmKey = regexp.MustCompile(`^/?((?:@[^/]+/)?[^/@(]+)[/@]([^_(]+)`)

type pnpmIdentity struct{ name, version string }

func splitPnpmKey(key string) (pnpmIdentity, bool) {
	match := pnpmKey.FindStringSubmatch(key)
	if match == nil {
		return pnpmIdentity{}, false
	}
	return pnpmIdentity{match[1], match[2]}, true
}

func pnpmReference(name, version string) string {
	reference := strings.TrimPrefix(version, "npm:")
	// An importer can give just the version and a peer suffix containing its own @.
	if before, _, found := strings.Cut(reference, "_"); found && validVersion(before) {
		return name + "@" + reference
	}
	if _, keyed := splitPnpmKey(reference); keyed {
		return strings.TrimPrefix(reference, "/")
	}
	return name + "@" + reference
}

type importerDependency struct{ name, version, field string }

// importerDependencies lists the direct dependencies one importer declares.
func importerDependencies(importer *yamlNode) []importerDependency {
	result := []importerDependency{}
	for _, fieldName := range manifestFields {
		importer.child(fieldName).each(func(name string, node *yamlNode) {
			version := node.value
			if pinnedVersion := node.child("version"); pinnedVersion != nil && pinnedVersion.value != nil {
				version = pinnedVersion.value
			}
			if version != nil && *version != "" && !nonRegistryVersion.MatchString(*version) {
				result = append(result, importerDependency{name, *version, fieldName})
			}
		})
	}
	return result
}

type pnpmImporter struct {
	path string
	node *yamlNode
}

func pnpmImporters(lock *yamlNode) []pnpmImporter {
	listed := lock.child("importers")
	if listed == nil {
		return []pnpmImporter{{".", lock}}
	}
	importers := []pnpmImporter{}
	listed.each(func(path string, node *yamlNode) { importers = append(importers, pnpmImporter{path, node}) })
	return importers
}

// pnpmProductionVersions walks the snapshots from the production dependencies; false when the lockfile has none.
func pnpmProductionVersions(lock *yamlNode, importers []pnpmImporter) (map[pnpmIdentity]bool, bool) {
	snapshots := lock.child("snapshots")
	if snapshots == nil {
		return nil, false
	}
	pending := []string{}
	for _, importer := range importers {
		for _, dependency := range importerDependencies(importer.node) {
			if dependency.field != "devDependencies" {
				pending = append(pending, pnpmReference(dependency.name, dependency.version))
			}
		}
	}
	reached := map[string]bool{}
	versions := map[pnpmIdentity]bool{}
	for len(pending) > 0 {
		key := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if reached[key] {
			continue
		}
		reached[key] = true
		if identity, keyed := splitPnpmKey(key); keyed {
			versions[identity] = true
		}
		for _, fieldName := range []string{"dependencies", "optionalDependencies"} {
			snapshots.child(key).child(fieldName).each(func(name string, node *yamlNode) {
				if node.value != nil && *node.value != "" {
					pending = append(pending, pnpmReference(name, *node.value))
				}
			})
		}
	}
	return versions, true
}

// pnpmSource classifies one entry of `packages` by its key and its resolution.
func (collected *collection) pnpmSource(key string, identity pnpmIdentity, node *yamlNode) source {
	read := func(name string) string {
		if value := node.child("resolution").child(name); value != nil && value.value != nil {
			return *value.value
		}
		return ""
	}
	// The key holds the whole reference; the pattern that splits it stops at an underscore.
	reference := strings.TrimPrefix(strings.TrimPrefix(key, "/"), identity.name+"@")
	switch {
	// `runtime:` pins the Node.js binary itself, which is not an npm release.
	case strings.HasPrefix(identity.version, "runtime:"):
		return fromProject
	case read("type") == "directory":
		return fromProject
	case read("type") != "":
		return fromOutside
	case !namesRelease(identity.name, identity.version):
		return referenceSource(reference)
	}
	return collected.registries.addressSource(identity.name, read("tarball"))
}

func (collected *collection) readPnpm(request Request) error {
	lock, err := parseYamlMaps(request.Text)
	if err != nil {
		return err
	}
	importers := pnpmImporters(lock)
	declarations := map[string]*declarationList{}
	for _, importer := range importers {
		directory := resolvePath(request.Root, importer.path)
		if !system.IsPathInsideOrEqual(request.Root, directory) {
			continue
		}
		for _, dependency := range importerDependencies(importer.node) {
			identity, keyed := splitPnpmKey(pnpmReference(dependency.name, dependency.version))
			if !keyed {
				continue
			}
			key := identity.name + "@" + identity.version
			if declarations[key] == nil {
				declarations[key] = &declarationList{}
			}
			declarations[key].items = append(declarations[key].items, declaration{Directory: directory, Name: dependency.name})
		}
	}
	production, hasSnapshots := pnpmProductionVersions(lock, importers)
	lock.child("packages").each(func(key string, node *yamlNode) {
		identity, keyed := splitPnpmKey(key)
		if !keyed || !collected.keeps(collected.pnpmSource(key, identity, node), key) {
			return
		}
		added := pinned(identity.name, identity.version, node.line)
		if hasSnapshots {
			added.Dev = !production[identity]
		} else {
			flag := node.child("dev")
			added.Dev = flag != nil && flag.value != nil && *flag.value == "true"
		}
		if declared := declarations[added.identity]; declared != nil {
			added.Direct = true
			added.declared = declared
			added.Declarations = declared.items[:len(declared.items):len(declared.items)]
		}
		collected.add(added)
	})
	return nil
}
