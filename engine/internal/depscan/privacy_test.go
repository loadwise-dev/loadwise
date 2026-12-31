package depscan

// What leaves the machine, in every lockfile format and under every setting that names a registry. A dependency from git,
// a URL, a tarball file or a private registry is never named; one from a public registry or the project's default is.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const (
	privateHost    = "https://npm.internal.invalid/"
	privateTarball = privateHost + "secret-pkg/-/secret-pkg-1.0.0.tgz"
	mirrorHost     = "https://mirror.internal.invalid/"
	publicTarball  = "https://registry.npmjs.org/secret-pkg/-/secret-pkg-1.0.0.tgz"
	scopedName     = "@acme/secret-pkg"
)

type outcome int

const (
	// sent is looked up; skipped is not named and counted in the note; local is the project's own folder.
	sent outcome = iota
	skipped
	local
)

type privacyCase struct {
	files map[string]string
	// home are files of the user's folder, environment the variables of the lookup.
	home        map[string]string
	environment map[string]string
	want        outcome
}

// The lockfiles of one package; an empty address is one the lockfile does not record.
func npmLockOf(name, address string) string {
	entry := `{"version":"1.0.0"}`
	if address != "" {
		entry = `{"version":"1.0.0","resolved":"` + address + `"}`
	}
	return `{"lockfileVersion":3,"packages":{"":{},"node_modules/` + name + `":` + entry + `}}`
}

func pnpmEntry(key, resolution string) string {
	return "lockfileVersion: '9.0'\npackages:\n  '" + key + "': " + resolution + "\nsnapshots:\n  '" + key + "': {}\n"
}

func pnpmLockOf(name, address string) string {
	resolution := "{resolution: {integrity: x}}"
	if address != "" {
		resolution = "{resolution: {integrity: x, tarball: " + address + "}}"
	}
	return pnpmEntry(name+"@1.0.0", resolution)
}

func classicEntry(selector, resolved string) string {
	text := "# yarn lockfile v1\n\n\"" + selector + "\":\n  version \"1.0.0\"\n"
	if resolved != "" {
		text += "  resolved \"" + resolved + "\"\n"
	}
	return text
}

func classicLockOf(name, address string) string { return classicEntry(name+"@^1.0.0", address) }

func berryEntry(selector, resolution string) string {
	return "__metadata:\n  version: 8\n\n\"" + selector + "\":\n  version: 1.0.0\n  resolution: \"" + resolution + "\"\n"
}

func berryLockOf(name, address string) string {
	resolution := name + "@npm:1.0.0"
	if address != "" {
		resolution += "::__archiveUrl=" + strings.NewReplacer(":", "%3A", "/", "%2F").Replace(address)
	}
	return berryEntry(name+"@npm:^1.0.0", resolution)
}

func bunEntry(entry string) string {
	return `{"lockfileVersion":1,"workspaces":{"":{"name":"app"}},"packages":{"secret-pkg":` + entry + `}}`
}

func bunLockOf(name, address string) string {
	return bunEntry(`["` + name + `@1.0.0","` + address + `",{},"sha512-x"]`)
}

func denoLockOf(name, address string) string {
	entry := `{}`
	if address != "" {
		entry = `{"tarball":"` + address + `"}`
	}
	return `{"version":"5","npm":{"` + name + `@1.0.0":` + entry + `}}`
}

type lockFormat struct {
	file string
	of   func(name, address string) string
	// strict formats skip what any override leaves unsaid, and every registry but the public npm one.
	strict bool
}

var lockFormats = map[string]lockFormat{
	"npm":          {file: "package-lock.json", of: npmLockOf},
	"pnpm":         {file: "pnpm-lock.yaml", of: pnpmLockOf},
	"yarn classic": {file: "yarn.lock", of: classicLockOf},
	"berry":        {file: "yarn.lock", of: berryLockOf},
	"bun":          {file: "bun.lock", of: bunLockOf, strict: true},
	"deno":         {file: "deno.lock", of: denoLockOf, strict: true},
}

func registryCases(cases map[string]privacyCase) {
	for format, lock := range lockFormats {
		plain := func(name, address string) map[string]string {
			return map[string]string{lock.file: lock.of(name, address)}
		}
		add := func(label string, entry privacyCase) { cases[format+" "+label] = entry }
		with := func(files map[string]string, name, contents string) map[string]string {
			files[name] = contents
			return files
		}
		// A plain registry is the default: a company mirror keeps its advisories, except where bun and deno are stricter.
		mirrored := sent
		if lock.strict {
			mirrored = skipped
		}
		mirror := "registry=" + mirrorHost + "\n"
		add("unrecorded address", privacyCase{files: plain("secret-pkg", ""), want: sent})
		add("public tarball", privacyCase{files: plain("secret-pkg", publicTarball), want: sent})
		add("private tarball", privacyCase{files: plain("secret-pkg", privateTarball), want: skipped})
		add("mirror in project npmrc", privacyCase{files: with(plain("secret-pkg", ""), ".npmrc", mirror), want: mirrored})
		add("mirror in user npmrc", privacyCase{files: plain("secret-pkg", ""), home: map[string]string{".npmrc": mirror}, want: mirrored})
		add("other host than the mirror", privacyCase{files: with(plain("secret-pkg", privateTarball), ".npmrc", mirror), want: skipped})
		add("public default, private tarball", privacyCase{files: with(plain("secret-pkg", privateTarball), ".npmrc", "registry=https://registry.npmjs.org/\n"), want: skipped})

		// A scope with a registry of its own is private.
		scoped := "@acme:registry=" + privateHost + "\n"
		add("scoped project npmrc", privacyCase{files: with(plain(scopedName, ""), ".npmrc", scoped), want: skipped})
		add("scoped user npmrc", privacyCase{files: plain(scopedName, ""), home: map[string]string{".npmrc": scoped}, want: skipped})
		add("scoped over a public tarball", privacyCase{files: with(plain(scopedName, publicTarball), ".npmrc", scoped), want: skipped})
		add("another scope's registry", privacyCase{files: with(plain(scopedName, publicTarball), ".npmrc", "@other:registry="+privateHost+"\n"), want: sent})
		add("another package than the scope", privacyCase{files: with(plain("secret-pkg", publicTarball), ".npmrc", scoped), want: sent})
		add("scope set to a public registry", privacyCase{files: with(plain(scopedName, publicTarball), ".npmrc", "@acme:registry=https://registry.yarnpkg.com/\n"), want: sent})
		add("unreadable settings, scoped", privacyCase{files: with(plain(scopedName, ""), ".npmrc/entry", "x"), want: skipped})
	}
	// The default as each manager configures it.
	for name, entry := range map[string]struct {
		format string
		privacyCase
	}{
		"npm variable":        {"npm", privacyCase{environment: map[string]string{"NPM_CONFIG_REGISTRY": mirrorHost}}},
		"npm lower variable":  {"npm", privacyCase{environment: map[string]string{"npm_config_registry": mirrorHost}}},
		"npm expanded":        {"npm", privacyCase{home: map[string]string{".npmrc": "registry=${MIRROR}\n"}, environment: map[string]string{"MIRROR": mirrorHost}}},
		"npm user config":     {"npm", privacyCase{home: map[string]string{"other.npmrc": "registry=" + mirrorHost}, environment: map[string]string{"NPM_CONFIG_USERCONFIG": "$HOME/other.npmrc"}}},
		"pnpm workspace file": {"pnpm", privacyCase{files: map[string]string{"pnpm-workspace.yaml": "registries:\n  default: " + mirrorHost + "\n"}}},
		"classic yarnrc":      {"yarn classic", privacyCase{files: map[string]string{".yarnrc": "registry \"" + mirrorHost + "\"\n"}}},
		"classic variable":    {"yarn classic", privacyCase{environment: map[string]string{"YARN_REGISTRY": mirrorHost}}},
		"berry yarnrc":        {"berry", privacyCase{files: map[string]string{".yarnrc.yml": "npmRegistryServer: \"" + mirrorHost + "\"\n"}}},
		"berry user yarnrc":   {"berry", privacyCase{home: map[string]string{".yarnrc.yml": "npmRegistryServer: " + mirrorHost + "\n"}}},
		"berry variable":      {"berry", privacyCase{environment: map[string]string{"YARN_NPM_REGISTRY_SERVER": mirrorHost}}},
	} {
		lock := lockFormats[entry.format]
		made := entry.privacyCase
		if made.files == nil {
			made.files = map[string]string{}
		}
		made.files[lock.file] = lock.of("secret-pkg", mirrorHost+"secret-pkg.tgz")
		made.want = sent
		cases["mirror default, "+name] = made
	}
	// The scope settings of the other managers.
	for name, entry := range map[string]struct {
		format, settings, text string
	}{
		"classic yarnrc scope": {"yarn classic", ".yarnrc", "\"@acme:registry\" \"" + privateHost + "\"\n"},
		"berry scope":          {"berry", ".yarnrc.yml", "npmScopes:\n  acme:\n    npmRegistryServer: \"" + privateHost + "\"\n"},
		"berry flow scope":     {"berry", ".yarnrc.yml", "npmScopes: {acme: {npmRegistryServer: '" + privateHost + "'}}\n"},
		"pnpm workspace scope": {"pnpm", "pnpm-workspace.yaml", "registries:\n  '@acme': " + privateHost + "\n"},
		"bunfig scope":         {"bun", "bunfig.toml", "[install.scopes]\n\"@acme\" = \"" + privateHost + "\"\n"},
		"bunfig scope table":   {"bun", "bunfig.toml", "[install.scopes.acme]\nurl = \"" + privateHost + "\"\n"},
		"bunfig scope token":   {"bun", "bunfig.toml", "[install.scopes]\nacme = { token = \"x\", url = \"$PRIVATE\" }\n"},
		"unparsed scope value": {"npm", ".npmrc", "@acme:registry=${UNSET}/\n"},
	} {
		lock := lockFormats[entry.format]
		cases[name] = privacyCase{files: map[string]string{lock.file: lock.of(scopedName, publicTarball), entry.settings: entry.text}, want: skipped}
	}
}

// globalCases are the settings of a whole machine, and what pnpm noted at its last install.
func globalCases(cases map[string]privacyCase) {
	scope := "@acme:registry=" + privateHost + "\n"
	scopeMap := "registries:\n  '@acme': " + privateHost + "\n"
	add := func(label, format string, home, environment map[string]string) {
		lock := lockFormats[format]
		cases["global "+label] = privacyCase{files: map[string]string{lock.file: lock.of(scopedName, "")}, home: home,
			environment: environment, want: skipped}
	}
	configHome := map[string]string{"XDG_CONFIG_HOME": "$HOME/xdg"}
	add("pnpm rc", "pnpm", map[string]string{"xdg/pnpm/rc": scope}, configHome)
	add("pnpm auth.ini", "pnpm", map[string]string{"xdg/pnpm/auth.ini": scope}, configHome)
	add("pnpm config.yaml", "pnpm", map[string]string{"xdg/pnpm/config.yaml": scopeMap}, configHome)
	add("pnpm default folder", "pnpm", map[string]string{".config/pnpm/rc": scope, "Library/Preferences/pnpm/rc": scope}, nil)
	add("npmrc named", "npm", map[string]string{"machine.npmrc": scope}, map[string]string{"npm_config_globalconfig": "$HOME/machine.npmrc"})
	add("npmrc below the prefix", "npm", map[string]string{"prefix/etc/npmrc": scope}, map[string]string{"NPM_CONFIG_PREFIX": "$HOME/prefix"})
	add("npmrc below the user's prefix", "pnpm", map[string]string{".npmrc": "prefix = ~/prefix\n", "prefix/etc/npmrc": scope}, nil)
	// Node's folder is the prefix on Windows and the one above it elsewhere.
	add("npmrc beside node", "npm", map[string]string{"node/etc/npmrc": scope, "node/bin/etc/npmrc": scope},
		map[string]string{"LOADWISE_NODE_PATH": "$HOME/node/bin/node"})

	for label, modules := range map[string]string{
		"JSON": "{\n  \"hoistedDependencies\": {\n    \"a@1.0.0\": {\n      \"a\": \"private\"\n    }\n  },\n  \"registries\": {\n    \"default\": \"https://registry.npmjs.org/\",\n    \"@acme\": \"" + privateHost + "\"\n  },\n  \"skipped\": []\n}",
		"YAML": "layoutVersion: 5\n" + scopeMap,
	} {
		cases["pnpm modules "+label] = privacyCase{files: map[string]string{"pnpm-lock.yaml": pnpmLockOf(scopedName, ""),
			"node_modules/.modules.yaml": modules}, want: skipped}
	}
	mirrored := map[string]string{"xdg/pnpm/rc": "registry=" + mirrorHost + "\n"}
	cases["global pnpm mirror"] = privacyCase{files: map[string]string{"pnpm-lock.yaml": pnpmLockOf("secret-pkg", mirrorHost+"secret-pkg.tgz")},
		home: mirrored, environment: configHome, want: sent}
	cases["global pnpm mirror is not npm's"] = privacyCase{files: map[string]string{"package-lock.json": npmLockOf("secret-pkg", mirrorHost+"secret-pkg.tgz")},
		home: mirrored, environment: configHome, want: skipped}
}

func sourceCases(cases map[string]privacyCase) {
	npm := func(address string) privacyCase {
		return privacyCase{files: map[string]string{"package-lock.json": npmLockOf("secret-pkg", address)}, want: skipped}
	}
	pnpm := func(key, resolution string, want outcome) privacyCase {
		return privacyCase{files: map[string]string{"pnpm-lock.yaml": pnpmEntry(key, resolution)}, want: want}
	}
	yarn := func(text string, want outcome) privacyCase {
		return privacyCase{files: map[string]string{"yarn.lock": text}, want: want}
	}
	bun := func(entry string, want outcome) privacyCase {
		return privacyCase{files: map[string]string{"bun.lock": bunEntry(entry)}, want: want}
	}
	for label, address := range map[string]string{
		"git+ssh": "git+ssh://git@host.invalid/org/secret-pkg.git#abc", "git+https": "git+https://host.invalid/secret-pkg.git#abc",
		"git": "git://host.invalid/secret-pkg.git", "ssh": "ssh://git@host.invalid/secret-pkg.git", "scp": "git@host.invalid:org/secret-pkg.git",
		"github": "github:org/secret-pkg#abc", "gitlab": "gitlab:org/secret-pkg", "bitbucket": "bitbucket:org/secret-pkg",
		"url": "https://host.invalid/secret.tgz", "file tarball": "file:vendor/secret-pkg.tgz",
	} {
		cases["npm "+label] = npm(address)
	}
	cases["npm linked folder"] = privacyCase{files: map[string]string{"package-lock.json": `{"lockfileVersion":3,"packages":{"":{},"node_modules/secret-pkg":{"link":true,"resolved":"../secret-pkg"}}}`}, want: local}

	for label, reference := range map[string]string{
		"git+ssh": "git+ssh://git@host.invalid/org/repo.git#abc", "git+https": "git+https://host.invalid/my_repo.git#abc",
		"scp": "git@host.invalid:org/repo.git", "url": "https://host.invalid/secret.tgz", "github": "github:org/repo",
		"file tarball": "file:vendor/secret-pkg.tgz",
	} {
		cases["pnpm "+label] = pnpm("secret-pkg@"+reference, "{version: 1.0.0}", skipped)
	}
	cases["pnpm git resolution"] = pnpm("secret-pkg@1.0.0", "{resolution: {type: git, repo: host.invalid, commit: abc}}", skipped)
	cases["pnpm old host key"] = pnpm("npm.internal.invalid/secret-pkg/1.0.0", "{dev: false}", skipped)
	cases["pnpm folder"] = pnpm("secret-pkg@file:../secret-pkg", "{resolution: {type: directory, directory: ../secret-pkg}}", local)

	for label, reference := range map[string]string{
		"git": "git://host.invalid/repo.git", "git+ssh": "git+ssh://git@host.invalid/repo.git", "scp": "git@host.invalid:org/repo.git",
		"github": "github:org/repo", "shorthand": "org/secret-repo#abc", "url": "https://host.invalid/secret.tgz",
		"file tarball": "file:../secret-pkg.tgz",
	} {
		cases["yarn classic "+label] = yarn(classicEntry("secret-pkg@"+reference, reference), skipped)
	}
	cases["yarn classic folder"] = yarn(classicEntry("secret-pkg@file:../secret-pkg", ""), local)
	for label, reference := range map[string]string{
		"git over https": "https://host.invalid/repo.git#commit=abc", "git over ssh": "git@host.invalid:org/repo.git#commit=abc",
		"git+ssh": "git+ssh://git@host.invalid/repo.git#commit=abc", "file tarball": "file:../secret-pkg.tgz::locator=app",
	} {
		cases["berry "+label] = yarn(berryEntry("secret-pkg@"+reference, "secret-pkg@"+reference), skipped)
	}
	cases["berry short selector, git locator"] = yarn(berryEntry("secret-pkg@npm:^1.0.0", "secret-pkg@https://host.invalid/repo.git#commit=abc"), skipped)
	cases["berry file"] = yarn(berryEntry("secret-pkg@file:../secret-pkg::locator=app", "secret-pkg@file:../secret-pkg#../secret-pkg"), local)
	cases["berry portal"] = yarn(berryEntry("secret-pkg@portal:../secret-pkg", "secret-pkg@portal:../secret-pkg"), local)
	cases["berry workspace"] = yarn(berryEntry("secret-pkg@workspace:packages/secret", "secret-pkg@workspace:packages/secret"), local)

	cases["pnpm runtime"] = pnpm("secret-pkg@runtime:22.0.0", "{resolution: {type: variations}}", local)
	patched := berryEntry("secret-pkg@patch:secret-pkg@npm%3A@acme/real@^1.0.0#x", "secret-pkg@patch:@acme/real@npm%3A1.0.0#x")
	cases["berry patched alias"] = yarn(patched, sent)
	cases["berry patched alias of a private scope"] = privacyCase{files: map[string]string{"yarn.lock": patched,
		".yarnrc.yml": "npmScopes:\n  acme:\n    npmRegistryServer: \"" + privateHost + "\"\n"}, want: skipped}

	cases["bun git"] = bun(`["secret-pkg@git+ssh://git@host.invalid/repo.git#abc",{},"abc"]`, skipped)
	cases["bun github"] = bun(`["secret-pkg@github:org/repo#abc",{},"abc"]`, skipped)
	cases["bun file"] = bun(`["secret-pkg@file:../secret-pkg",{}]`, local)
	cases["bun variable override"] = privacyCase{files: map[string]string{"bun.lock": bunLockOf("secret-pkg", "")},
		environment: map[string]string{"BUN_CONFIG_REGISTRY": privateHost}, want: skipped}
}

func TestPrivatePackagesInRequests(t *testing.T) {
	cases := map[string]privacyCase{}
	registryCases(cases)
	globalCases(cases)
	sourceCases(cases)
	var mutex sync.Mutex
	var requests []string
	mock := &mockOSV{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		mutex.Lock()
		requests = append(requests, request.URL.String()+" "+string(body))
		mutex.Unlock()
		request.Body = io.NopCloser(strings.NewReader(string(body)))
		mock.ServeHTTP(writer, request)
	}))
	defer server.Close()
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			home := project(t, entry.home)
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			environment := map[string]string{"LOADWISE_OSV_URL": server.URL}
			for variable, value := range entry.environment {
				environment[variable] = strings.ReplaceAll(value, "$HOME", home)
			}
			mutex.Lock()
			requests = nil
			mutex.Unlock()
			report, printed, err := Scan(context.Background(), optionsFor(t, environment), project(t, entry.files))
			if err != nil {
				t.Fatal(err)
			}
			mutex.Lock()
			defer mutex.Unlock()
			asked := strings.Join(requests, "\n")
			if entry.want == sent {
				if !strings.Contains(asked, "secret-pkg") {
					t.Errorf("not looked up: %q %s", printed, asked)
				}
				return
			}
			if strings.Contains(asked, "secret") || strings.Contains(asked, ".invalid") {
				t.Errorf("named: %s", asked)
			}
			coverage := report.Object("dependencyCoverage")
			unchecked, _ := coverage.Number("skippedIdentities")
			onPurpose, _ := coverage.Number("skippedOnPurpose")
			// Bun and Deno count every skip as a gap; for the others only a source that cannot be told is one.
			gap := entry.files["bun.lock"] != "" || entry.files["deno.lock"] != "" || strings.Contains(name, "unreadable")
			want := [2]float64{}
			if entry.want == skipped && gap {
				want = [2]float64{1, 0}
			} else if entry.want == skipped {
				want = [2]float64{0, 1}
			}
			noted := strings.Contains(printed, "skipped 1 ") || strings.Contains(printed, "and 1 non-public-registry") ||
				strings.Contains(printed, "never sent")
			if [2]float64{unchecked, onPurpose} != want || entry.want == skipped && !noted {
				t.Errorf("counted %v and %v, note %q", unchecked, onPurpose, printed)
			}
		})
	}
}
