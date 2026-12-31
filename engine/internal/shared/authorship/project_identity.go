package authorship

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var (
	dottedCopyright = regexp.MustCompile(`(?i)(?:copyright|©|&copy;)[ \t]*(?:\(c\)|©|&copy;|:)?[ \t]*(?:by[ \t]+)?((?:\d{4}|present|[ \t,–-])*)(?:by[ \t]+)?([^\r\n*|]{2,90})`)
	plainCopyright  = regexp.MustCompile(`(?i)\(c\)[ \t]+(?:\d{4}(?:[ \t\d,–-]|present\b)*|by[ \t]+)?((?-i:\p{Lu})[^\r\n*|]{1,90})`)
	// Licence prose uses the word without naming anybody.
	copyrightProse = regexp.MustCompile(`(?i)^(?:notices?|holders?|owners?|ownership|laws?|and|is|are|licen[cs]e|statement|messages?|in|on|to|for|or|free software)\b`)
	contactDetails = regexp.MustCompile(`https?:\S+|\S+@\S+|<[^>]*>|\([^)]*\)`)
	notAlphanumer  = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	repositoryPath = regexp.MustCompile(`([\w.-]+)/([\w.-]+?)(?:\.git)?/?$`)
)

// Words that occur in unrelated holders' names.
var commonHolderWords = wordSet("all rights reserved the and or of by to its inc llc ltd limited gmbh corp corporation company co " +
	"other others contributors contributor authors author team project foundation affiliates present licensed released license under mit " +
	"software technologies technology labs systems group open source javascript community copyright text holder organization institute university free")

func wordSet(words string) map[string]bool {
	set := make(map[string]bool)
	for _, word := range strings.Fields(words) {
		set[word] = true
	}
	return set
}

func holderNames(text string) []string {
	names := []string{}
	add := func(holder string) {
		holder = strings.TrimSpace(holder)
		if copyrightProse.MatchString(holder) {
			return
		}
		if name := strings.Join(holderWords(holder), " "); len(name) > 1 {
			names = append(names, name)
		}
	}
	for _, match := range dottedCopyright.FindAllStringSubmatch(text, -1) {
		add(match[2])
	}
	for _, match := range plainCopyright.FindAllStringSubmatch(text, -1) {
		add(match[1])
	}
	return names
}

var copyrightLine = regexp.MustCompile(`(?i)^\W*(?:copyright|\(c\)|©)|(?:copyright|\(c\)|©)[^\r\n]*\d{4}`)

// licenseHolders skips the terms of the licence, which mention copyright too.
func licenseHolders(license string) []string {
	return copyrightHolders(firstBytes(license, maxAttributionBytes))
}

func copyrightHolders(text string) []string {
	holders := []string{}
	for line := range strings.Lines(text) {
		if copyrightLine.MatchString(line) {
			holders = append(holders, holderNames(line)...)
		}
	}
	return holders
}

// holderWords drops contact details, years and words that name nobody.
func holderWords(holder string) []string {
	words := []string{}
	for _, word := range strings.Fields(notAlphanumer.ReplaceAllString(contactDetails.ReplaceAllString(strings.ToLower(holder), " "), " ")) {
		if !commonHolderWords[word] && strings.Trim(word, "0123456789") != "" {
			words = append(words, word)
		}
	}
	return words
}

// projectIdentity knows the names under which this project publishes its own
// files, and how often a holder appears in them.
type projectIdentity struct {
	names  map[string]bool
	census map[string]int
	sample int
	// Folders named after the holder whose files they hold, with that name.
	confined map[string]string
	// The packages that the root manifest installs.
	dependencies map[string]bool
	// The package manifests of every folder.
	manifests map[string][]string
}

var rootLicenses = []string{"LICENSE", "LICENSE.md", "LICENSE.txt", "LICENCE", "LICENCE.md", "LICENCE.txt", "COPYING", "license", "license.md", "license.txt"}

var manifestNames = wordSet(".bower.json bower.json package.json component.json composer.json")

var goModule = regexp.MustCompile(`(?m)^module\s+"?([^"\s]+?)(?:/v\d+)?"?\s*$`)

const (
	// Enough headers to tell a project-wide notice from a few copied files.
	censusFiles     = 120
	minHouseFiles   = 3
	houseShare      = 10
	minIdentityWord = 4
)

func (copies *Judge) identity() *projectIdentity {
	if copies.project != nil {
		return copies.project
	}
	identity := &projectIdentity{names: make(map[string]bool), census: make(map[string]int), confined: make(map[string]string), dependencies: make(map[string]bool), manifests: make(map[string][]string)}
	copies.project = identity
	identity.addName(path.Base(copies.root))
	identity.addDependencies(copies.text("package.json"))
	named := identity.addManifest(copies.text("package.json"))
	if module := goModule.FindStringSubmatch(copies.text("go.mod")); module != nil {
		identity.addName(path.Base(module[1]))
		identity.addName(path.Base(path.Dir(module[1])))
	}
	listed := make(map[string]bool)
	scripts := []string{}
	for _, file := range copies.inventory() {
		if !strings.Contains(file, "/") {
			listed[file] = true
		}
		if strings.HasSuffix(file, ".json") && manifestNames[path.Base(file)] {
			identity.manifests[path.Dir(file)] = append(identity.manifests[path.Dir(file)], file)
		}
		for _, extension := range scriptExtensions {
			// The notices in a vendor folder are not the project's, however many there are.
			if strings.HasSuffix(file, extension) && !vendorPath.MatchString(file) {
				scripts = append(scripts, file)
				break
			}
		}
	}
	if !named {
		for _, file := range identity.topManifests() {
			identity.addManifest(copies.text(file))
		}
	}
	for _, name := range rootLicenses {
		if listed[name] {
			for _, holder := range licenseHolders(copies.text(name)) {
				identity.addName(holder)
			}
		}
	}
	sites := make(map[string][]string)
	step := max(1, len(scripts)/censusFiles)
	for index := 0; index < len(scripts); index += step {
		identity.sample++
		counted := make(map[string]bool)
		for _, holder := range holderNames(attributionHeader(copies.text(scripts[index]))) {
			if !counted[holder] {
				counted[holder] = true
				identity.census[holder]++
				sites[holder] = append(sites[holder], scripts[index])
			}
		}
	}
	for holder, files := range sites {
		if copies.isLibraryAuthor(holder, files) {
			delete(identity.census, holder)
			continue
		}
		identity.confine(holder, files)
	}
	return identity
}

// isLibraryAuthor recognises the holder whose files all sit in assets/editor/, where the licence and editor.js name that
// holder. Such a library can hold most notices of a project that writes none itself.
func (copies *Judge) isLibraryAuthor(holder string, files []string) bool {
	if copies.project.ownsWord(holder) {
		return false
	}
	holdsOutside := func(folder string) bool {
		return slices.ContainsFunc(commentedExtensions, func(extension string) bool { return copies.isHouseOutside(folder, extension, []string{holder}) })
	}
	for folder := path.Dir(files[0]); libraryPath.MatchString(path.Dir(folder) + "/"); folder = path.Dir(folder) {
		if slices.ContainsFunc(files, func(file string) bool { return !strings.HasPrefix(file, folder+"/") }) {
			continue
		}
		if holders, _ := copies.folderLicense(folder); slices.Contains(holders, holder) && copies.mainNamesHolder(folder, copies.filesIn(folder), []string{holder}) && !holdsOutside(folder) {
			// A site of any size adds plugins of its own to such a library, so the licence does not cover every file.
			copies.licensed[folder] = false
			return true
		}
	}
	return false
}

// Code that a project writes itself also sits in a folder named after its company.
var sourceFolder = regexp.MustCompile(`(?i)(?:^|/)(?:src|packages?|apps?|modules?|crates|internal|cmd|pkg|services?|java|main|sources?|projects|plugins|extensions|addons)/`)

// confine takes a holder out of the census when its files sit in folders for libraries, or nearly all in one folder that
// is named after it, while the project has files elsewhere: a large library can outnumber the project that copied it.
func (identity *projectIdentity) confine(holder string, files []string) {
	if len(files) < minHouseFiles || identity.sample-len(files) < minHouseFiles || identity.names[productName(holder)] || identity.ownsWord(holder) {
		return
	}
	if !slices.ContainsFunc(files, func(file string) bool { return !scriptLibrary.MatchString(file) }) {
		delete(identity.census, holder)
		return
	}
	name := productName(holder)
	for folder := path.Dir(files[0]); folder != "." && folder != "/"; folder = path.Dir(folder) {
		if productName(path.Base(folder)) != name || sourceFolder.MatchString(folder+"/") {
			continue
		}
		elsewhere := 0
		for _, file := range files {
			if !strings.HasPrefix(file, folder+"/") {
				elsewhere++
			}
		}
		// A second, smaller copy can sit elsewhere.
		if elsewhere*houseShare <= len(files) {
			identity.confined[folder] = name
			delete(identity.census, holder)
		}
		return
	}
}

func (identity *projectIdentity) addName(name string) {
	// Nothing is left of "JS Foundation", so an empty name would make its libraries the project's own.
	if product := productName(name); product != "" {
		identity.names[product] = true
	}
	for _, word := range holderWords(name) {
		if len(word) >= minIdentityWord {
			identity.names[word] = true
		}
	}
}

// topManifests returns the package manifests nearest to the root. An application in another language keeps the one of its
// front end in assets/ or client/, and nothing at the root says so.
func (identity *projectIdentity) topManifests() []string {
	top, depth := []string{}, 0
	for folder := range identity.manifests {
		file := folder + "/package.json"
		if folder == "." || !slices.Contains(identity.manifests[folder], file) || libraryPath.MatchString(path.Dir(folder)+"/") {
			continue
		}
		level := strings.Count(file, "/")
		if len(top) == 0 || level < depth {
			top, depth = nil, level
		}
		if level == depth {
			top = append(top, file)
		}
	}
	return top
}

func (identity *projectIdentity) addDependencies(text string) {
	var manifest struct{ Dependencies, DevDependencies map[string]any }
	if json.Unmarshal([]byte(text), &manifest) != nil {
		return
	}
	for _, installed := range []map[string]any{manifest.Dependencies, manifest.DevDependencies} {
		for name := range installed {
			identity.dependencies[productName(path.Base(name))] = true
		}
	}
}

// addManifest tells whether the manifest names the project.
func (identity *projectIdentity) addManifest(text string) bool {
	var manifest struct {
		Name, Homepage     string
		Author, Repository json.RawMessage
	}
	if json.Unmarshal([]byte(text), &manifest) != nil {
		return false
	}
	identity.addName(manifest.Name)
	identity.addName(stringOrField(manifest.Author, "name"))
	if match := repositoryPath.FindStringSubmatch(stringOrField(manifest.Repository, "url")); match != nil {
		identity.addName(match[1])
		identity.addName(match[2])
	}
	if host := homepageHost.FindStringSubmatch(manifest.Homepage); host != nil {
		identity.addName(host[1])
	}
	return manifest.Name != ""
}

func stringOrField(value json.RawMessage, field string) string {
	var text string
	if json.Unmarshal(value, &text) == nil {
		return text
	}
	var object map[string]any
	if json.Unmarshal(value, &object) != nil {
		return ""
	}
	text, _ = object[field].(string)
	return text
}

func (identity *projectIdentity) owns(holder string) bool {
	if identity.isHouse(identity.census[holder]) || identity.names[productName(holder)] {
		return true
	}
	if identity.ownsWord(holder) {
		return true
	}
	// A shorter form of the usual holder is the same company.
	for house, count := range identity.census {
		if identity.isHouse(count) && (strings.HasPrefix(house, holder+" ") || strings.HasPrefix(holder, house+" ")) {
			return true
		}
	}
	return false
}

func (identity *projectIdentity) ownsWord(text string) bool {
	for _, word := range holderWords(text) {
		if len(word) >= minIdentityWord && identity.names[word] {
			return true
		}
	}
	return false
}

func (identity *projectIdentity) isHouse(count int) bool {
	return count >= minHouseFiles && count*houseShare >= identity.sample
}
