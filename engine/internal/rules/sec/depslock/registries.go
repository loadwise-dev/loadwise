package depslock

// Which lockfile entries may be named to an advisory service. A package is private when it comes from git, a URL or a
// tarball outside a registry, or from a registry that is neither public nor the project's default one. The caller reads
// the settings files; this file parses them and judges addresses.

import (
	"net/url"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var publicRegistryHosts = []string{"registry.npmjs.org", "registry.yarnpkg.com"}

// Registries is what the settings of a project and its user say about where packages come from.
type Registries struct {
	// DefaultHost is the host of the default registry when it is not a public one, "" otherwise.
	DefaultHost string `json:"defaultHost,omitempty"`
	// PrivateScopes are the "@scope"s configured with a registry that is neither public nor the default.
	PrivateScopes []string `json:"privateScopes,omitempty"`
	// ScopesUnknown says a settings file could not be read, so no scoped package is known to use the default.
	ScopesUnknown bool `json:"scopesUnknown,omitempty"`
}

// hostOf is the lower-case host of an http(s) address, "" for anything else.
func hostOf(address string) string {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	host := strings.ToLower(parsed.Host)
	if port := parsed.Port(); port == "443" && parsed.Scheme == "https" || port == "80" && parsed.Scheme == "http" {
		return strings.ToLower(parsed.Hostname())
	}
	return host
}

func (registries Registries) hosts(address string) bool {
	host := hostOf(address)
	return host != "" && (slices.Contains(publicRegistryHosts, host) || host == registries.DefaultHost)
}

func scopeOf(name string) string {
	if scope, _, scoped := strings.Cut(name, "/"); scoped && strings.HasPrefix(scope, "@") {
		return scope
	}
	return ""
}

// privateScope says the package's scope is configured with a registry of its own.
func (registries Registries) privateScope(name string) bool {
	return slices.Contains(registries.PrivateScopes, scopeOf(name))
}

// unnamedSource says nothing tells where a package without a registry address came from.
func (registries Registries) unnamedSource(name string) bool {
	return registries.ScopesUnknown && scopeOf(name) != ""
}

// source is where a lockfile entry comes from.
type source int

const (
	fromRegistry source = iota
	// fromOutside is git, a URL, a tarball file or a private registry: not named, and counted as skipped on purpose.
	fromOutside
	// fromUnresolved is an entry whose source cannot be told: not named, and counted as not checked.
	fromUnresolved
	// fromProject is a folder of the project itself: not named, and not counted.
	fromProject
)

var (
	ownProtocol = regexp.MustCompile(`^(?:link|workspace|portal):`)
	tarballFile = regexp.MustCompile(`(?i)\.(?:tgz|tar|tar\.gz)(?:[#?]|::|$)`)
)

// localSource is the source of a `file:` reference or a relative path: a tarball is a package from outside, a folder
// is the project's own.
func localSource(reference string) source {
	if tarballFile.MatchString(reference) {
		return fromOutside
	}
	return fromProject
}

// referenceSource classifies what a lockfile names instead of a release: a protocol, a path or an address.
func referenceSource(reference string) source {
	switch {
	case ownProtocol.MatchString(reference):
		return fromProject
	case strings.HasPrefix(reference, "file:") || strings.HasPrefix(reference, ".") || strings.HasPrefix(reference, "/"):
		return localSource(reference)
	}
	return fromOutside
}

// addressSource classifies the address a lockfile downloaded a package from; "" is the configured registry.
func (registries Registries) addressSource(name, address string) source {
	switch {
	case registries.privateScope(name):
		return fromOutside
	case address == "":
		if registries.unnamedSource(name) {
			return fromUnresolved
		}
		return fromRegistry
	case registries.hosts(address):
		return fromRegistry
	}
	return referenceSource(address)
}

// namesRelease says a name and version can be a registry release: a protocol or a path is neither.
func namesRelease(name, version string) bool {
	return !strings.ContainsAny(version, ":/") && !strings.Contains(name, ":") &&
		(!strings.Contains(name, "/") || scopeOf(name) != "" && strings.Count(name, "/") == 1)
}

// RegistryFile is one settings file: Kind is rc (.npmrc and .yarnrc), yarn (.yarnrc.yml), pnpm (pnpm-workspace.yaml)
// or bun (bunfig.toml).
type RegistryFile struct {
	Kind, Text string
}

// RegistrySetting is one configured registry; Scope is "" for the default one.
type RegistrySetting struct{ Scope, Address string }

var (
	rcRegistry = regexp.MustCompile(`(?m)^[ \t]*["']?(?:(@[^:"'\s=]+):)?registry["']?(?:[ \t]*=[ \t]*|[ \t]+)["']?([^"'\s;#]+)`)
	bunTable   = regexp.MustCompile(`^\[\s*install\.scopes(?:\.["']?([^"'\]]+)["']?)?\s*\]`)
	bunScope   = regexp.MustCompile(`^["']?(@?[A-Za-z0-9._-]+)["']?\s*=\s*(.*)$`)
	quotedURL  = regexp.MustCompile(`["'](https?://[^"']+|\$[^"']*)["']`)
	variable   = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::?-([^}]*))?\??\}`)
)

// Settings lists the registries one file configures, with `${NAME}` replaced from the environment. An error is a file
// whose scopes are unknown.
func (file RegistryFile) Settings(getenv func(string) string) ([]RegistrySetting, error) {
	expand := func(value string) string {
		return variable.ReplaceAllStringFunc(value, func(found string) string {
			parts := variable.FindStringSubmatch(found)
			if set := getenv(parts[1]); set != "" {
				return set
			}
			return parts[2]
		})
	}
	var settings []RegistrySetting
	add := func(scope, address string) {
		if scope != "" && !strings.HasPrefix(scope, "@") {
			scope = "@" + scope
		}
		settings = append(settings, RegistrySetting{scope, expand(address)})
	}
	switch file.Kind {
	case "rc":
		for _, match := range rcRegistry.FindAllStringSubmatch(file.Text, -1) {
			add(match[1], match[2])
		}
	case "bun":
		bunScopes(file.Text, add)
	default:
		document, err := parseYamlMaps(file.Text)
		if err != nil {
			return nil, err
		}
		value := func(node *yamlNode) (string, bool) {
			if node == nil || node.value == nil || *node.value == "" {
				return "", false
			}
			return *node.value, true
		}
		if address, ok := value(document.child("npmRegistryServer")); ok {
			add("", address)
		}
		document.child("npmScopes").each(func(scope string, node *yamlNode) {
			if address, ok := value(node.child("npmRegistryServer")); ok {
				add(scope, address)
			}
		})
		document.child("registries").each(func(scope string, node *yamlNode) {
			if address, ok := value(node); ok {
				if scope == "default" {
					scope = ""
				}
				add(scope, address)
			}
		})
	}
	return settings, nil
}

// bunScopes reads [install.scopes] of a bunfig.toml. A scope whose address is not written out stays one of its own.
func bunScopes(content string, add func(scope, address string)) {
	inScopes, table := false, ""
	for _, line := range splitLines(content) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			header := bunTable.FindStringSubmatch(line)
			inScopes, table = header != nil, ""
			if inScopes && header[1] != "" {
				table = header[1]
				add(table, "")
			}
			continue
		}
		match := bunScope.FindStringSubmatch(line)
		if !inScopes || match == nil {
			continue
		}
		scope := table
		if scope == "" {
			scope = match[1]
		} else if match[1] != "url" {
			continue
		}
		address := ""
		if found := quotedURL.FindStringSubmatch(match[2]); found != nil {
			address = found[1]
		}
		add(scope, address)
	}
}

// RegistriesOf judges settings: defaultAddress is the plain registry that applies, "" when none is configured.
func RegistriesOf(defaultAddress string, settings []RegistrySetting, unreadable bool) Registries {
	registries := Registries{ScopesUnknown: unreadable}
	if host := hostOf(defaultAddress); !slices.Contains(publicRegistryHosts, host) {
		registries.DefaultHost = host
	}
	// An address a bunfig table sets later replaces the placeholder of its header.
	written := map[string]bool{}
	for _, setting := range settings {
		written[setting.Scope] = written[setting.Scope] || setting.Address != ""
	}
	for _, setting := range settings {
		if setting.Scope == "" || setting.Address == "" && written[setting.Scope] || registries.hosts(setting.Address) {
			continue
		}
		if !slices.Contains(registries.PrivateScopes, setting.Scope) {
			registries.PrivateScopes = append(registries.PrivateScopes, setting.Scope)
		}
	}
	return registries
}
