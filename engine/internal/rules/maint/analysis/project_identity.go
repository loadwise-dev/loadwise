package analysis

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"
)

var (
	dottedCopyright = regexp.MustCompile(`(?i)(?:copyright|©|&copy;)[ \t]*(?:\(c\)|©|&copy;|:)?[ \t]*(?:by[ \t]+)?((?:\d{4}|present|[ \t,–-])*)(?:by[ \t]+)?([^\r\n*|]{2,90})`)
	plainCopyright  = regexp.MustCompile(`(?i)\(c\)[ \t]+(?:\d{4}[ \t\d,–-]*|by[ \t]+)?((?-i:\p{Lu})[^\r\n*|]{1,90})`)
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
	holders := []string{}
	for line := range strings.Lines(firstBytes(license, maxAttributionBytes)) {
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
}

var rootLicenses = []string{"LICENSE", "LICENSE.md", "LICENSE.txt", "LICENCE", "LICENCE.md", "LICENCE.txt", "COPYING", "license", "license.md", "license.txt"}

const (
	// Enough headers to tell a project-wide notice from a few copied files.
	censusFiles     = 120
	minHouseFiles   = 3
	houseShare      = 10
	minIdentityWord = 4
)

func (copies *copiedFiles) identity() *projectIdentity {
	if copies.project != nil {
		return copies.project
	}
	identity := &projectIdentity{names: make(map[string]bool), census: make(map[string]int)}
	copies.project = identity
	identity.addName(path.Base(copies.root))
	identity.addManifest(copies.text("package.json"))
	listed := make(map[string]bool)
	scripts := []string{}
	for _, file := range copies.inventory {
		if !strings.Contains(file, "/") {
			listed[file] = true
		}
		for _, extension := range scriptExtensions {
			if strings.HasSuffix(file, extension) {
				scripts = append(scripts, file)
				break
			}
		}
	}
	for _, name := range rootLicenses {
		if listed[name] {
			for _, holder := range licenseHolders(copies.text(name)) {
				identity.addName(holder)
			}
		}
	}
	step := max(1, len(scripts)/censusFiles)
	for index := 0; index < len(scripts); index += step {
		identity.sample++
		counted := make(map[string]bool)
		for _, holder := range holderNames(attributionHeader(copies.text(scripts[index]))) {
			if !counted[holder] {
				counted[holder] = true
				identity.census[holder]++
			}
		}
	}
	return identity
}

func (identity *projectIdentity) addName(name string) {
	identity.names[productName(name)] = true
	for _, word := range holderWords(name) {
		if len(word) >= minIdentityWord {
			identity.names[word] = true
		}
	}
}

func (identity *projectIdentity) addManifest(text string) {
	var manifest struct {
		Name, Homepage     string
		Author, Repository json.RawMessage
	}
	if json.Unmarshal([]byte(text), &manifest) != nil {
		return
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
