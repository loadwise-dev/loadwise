package authorship

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	// Enough files to tell whether a project is mostly one product.
	productSampleFiles = 40
	// Of four files sampled, more than this many of the product make the project that product.
	productShare = 3
	// The banner sits in one of the first comments; a later one speaks of a part.
	bannerComments = 3
	// Cyrillic, U+0400 and up, is the first of the scripts below.
	firstOtherScriptByte = 0xD0
)

var codeExtensions = wordSet(".js .mjs .cjs .ts .tsx .jsx .vue .svelte .php .py .java .go .cs .rb")

// The files of a product that a project copies are scripts, styles and PHP. It writes its own TypeScript, and edits the pages
// that it takes from a product.
var bannerExtensions = wordSet(".js .mjs .cjs .css .php")

var (
	// Folders where a team keeps the files of a product that it changed.
	overriddenPath = regexp.MustCompile(`(?i)(?:overwrit|overrid|patched)[^/]*/`)
	// No product file loads a neighbour this way, so the team wrote what does.
	loadsNeighbour = regexp.MustCompile(`(?:\brequire\(|\bfrom\s|\bimport\s)\s*["']\./`)
	// A comment in a script that most products do not write theirs in.
	otherScriptComment = regexp.MustCompile(`(?m)(?://|/\*|^[ \t]*\*|<!--)[^\n]*[\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}\p{Cyrillic}\p{Arabic}\p{Hebrew}\p{Thai}\p{Devanagari}]`)
	// The configuration that a product ships and its users edit: config.js, ueditor.config.js, mail_config.php.
	configurationFile = regexp.MustCompile(`^config\.|[._-]config\.`)
)

// products and the folders that are copies of them, found once.
type productIndex struct {
	folders map[string][]*product
	// Whether the project is the product, keyed by its name.
	own map[string]bool
	// The names that the root of the project gives it, nil until read.
	whole []string
	words map[string]bool
	// Matches a note signed with the name of the project.
	signed *regexp.Regexp
}

// productCopy returns why file is part of a copy of a well-known product, or "".
func (copies *Judge) productCopy(file, text string) string {
	if configurationFile.MatchString(path.Base(file)) {
		return ""
	}
	found := copies.productOf(file, text)
	if found == nil || copies.isTheProduct(found) || copies.namesProjectAsHolder(file, text) || copies.namesProjectInText(text) ||
		!found.commentsInChinese && hasOtherScriptComment(text) {
		return ""
	}
	return "This file is part of a copy of " + found.name + ". Check upstream before editing the copy."
}

// productOf returns the product whose banner, code or folder layout file shows, whatever the project is.
func (copies *Judge) productOf(file, text string) *product {
	if found := bannerProduct(file, text); found != nil {
		return found
	}
	if found := demoPageProduct(file, text); found != nil {
		return found
	}
	index := copies.productFolders()
	for folder := path.Dir(file); ; folder = path.Dir(folder) {
		below := strings.TrimPrefix(file, folder+"/")
		if folder == "." {
			below = file
		}
		for _, found := range index.folders[folder] {
			if found.covers.MatchString(below) {
				return found
			}
		}
		if folder == "." || folder == "/" {
			return nil
		}
	}
}

// bannerProduct reads the proof that a single file gives.
func bannerProduct(file, text string) *product {
	extension := strings.ToLower(path.Ext(file))
	if !bannerExtensions[extension] || overriddenPath.MatchString(file) {
		return nil
	}
	head := firstBytes(text, maxAttributionBytes)
	var comments []string
	for _, candidate := range products {
		if candidate.anchors == nil && candidate.body != nil {
			if candidate.path.MatchString(file) && candidate.body.MatchString(text) {
				return candidate
			}
			continue
		}
		if candidate.banner == nil || !strings.Contains(head, candidate.hint) || candidate.path != nil && !candidate.path.MatchString(file) {
			continue
		}
		if comments == nil {
			comments = bannerCandidates(file, text)
		}
		if slices.ContainsFunc(comments, func(comment string) bool {
			return candidate.banner.MatchString(comment) && !saysChanged(comment)
		}) && !(strings.Contains(text, `./`) && loadsNeighbour.MatchString(text)) {
			return candidate
		}
	}
	return nil
}

func bannerCandidates(file, text string) []string {
	// PHP files often guard against direct access above their banner, which only a search of every line start passes.
	comments := headerComments(text)
	if isPage(file) {
		comments = fileComments(file, text)
	}
	return comments[:min(len(comments), bannerComments)]
}

// productFolders walks the inventory once for the anchors of every product.
func (copies *Judge) productFolders() *productIndex {
	if copies.products != nil {
		return copies.products
	}
	index := &productIndex{folders: make(map[string][]*product), own: make(map[string]bool)}
	copies.products = index
	anchored := make(map[string][]*product)
	for _, candidate := range products {
		if candidate.anchors != nil {
			name := path.Base(candidate.anchors[0])
			anchored[name] = append(anchored[name], candidate)
		}
	}
	for _, file := range copies.inventory() {
		for _, candidate := range anchored[file[strings.LastIndexByte(file, '/')+1:]] {
			folder, found := strings.CutSuffix("/"+file, "/"+candidate.anchors[0])
			if !found {
				continue
			}
			folder = strings.TrimPrefix(folder, "/")
			if folder == "" {
				folder = "."
			}
			if copies.isCopyFolder(folder, candidate) {
				index.folders[folder] = append(index.folders[folder], candidate)
			}
		}
	}
	return index
}

// isCopyFolder tells whether folder holds every anchor of the product and the first shows the product's own words.
func (copies *Judge) isCopyFolder(folder string, candidate *product) bool {
	for _, anchor := range candidate.anchors[1:] {
		if !copies.files.FileExists(copies.root + "/" + path.Join(folder, anchor)) {
			return false
		}
	}
	proof := candidate.proof
	if proof == "" {
		proof = candidate.anchors[0]
	}
	file := path.Join(folder, proof)
	text := copies.text(file)
	if candidate.body != nil {
		return candidate.body.MatchString(text)
	}
	return slices.ContainsFunc(bannerCandidates(file, text), candidate.banner.MatchString)
}

// isTheProduct tells whether the project is the product, a fork of it, its plugin or its organisation, or consists of
// little else. Its findings are then the project's own.
func (copies *Judge) isTheProduct(found *product) bool {
	index := copies.productFolders()
	own, checked := index.own[found.name]
	if !checked {
		own = copies.isNamedAs(found) || copies.isMostly(found)
		index.own[found.name] = own
	}
	return own
}

// selfNames are the names that the root of the project gives it. The identity of the project also reads the manifest of a
// nested folder, which can be that of the copy.
func (copies *Judge) selfNames() (whole []string, words map[string]bool) {
	index := copies.productFolders()
	if index.words != nil {
		return index.whole, index.words
	}
	index.words = make(map[string]bool)
	add := func(name string) {
		if product := productName(name); product != "" {
			index.words[product] = true
		}
	}
	var manifest struct {
		Name               string
		Author, Repository json.RawMessage
	}
	root := path.Base(copies.root)
	index.whole = []string{productName(root)}
	if json.Unmarshal([]byte(copies.text("package.json")), &manifest) == nil {
		index.whole = append(index.whole, productName(manifest.Name))
		add(stringOrField(manifest.Author, "name"))
		if match := repositoryPath.FindStringSubmatch(stringOrField(manifest.Repository, "url")); match != nil {
			add(match[1])
			add(match[2])
		}
	}
	// A project of PHP has no other manifest to name itself in.
	var composer struct{ Name string }
	if json.Unmarshal([]byte(copies.text("composer.json")), &composer) == nil {
		for _, part := range strings.Split(composer.Name, "/") {
			add(part)
		}
	}
	for _, name := range index.whole {
		add(name)
	}
	for _, name := range rootLicenses {
		for _, holder := range licenseHolders(copies.text(name)) {
			add(holder)
		}
	}
	return index.whole, index.words
}

func (copies *Judge) isNamedAs(found *product) bool {
	whole, words := copies.selfNames()
	title := strings.TrimRight(productName(readmeTitle("README.md", firstBytes(copies.text("README.md"), originBytes))), "0123456789")
	return slices.ContainsFunc(found.keys, func(key string) bool {
		if words[key] || title == key {
			return true
		}
		return slices.ContainsFunc(whole, func(name string) bool {
			isPlugin := strings.Contains(name, key) && (strings.Contains(name, "plugin") || strings.Contains(name, "extension") || strings.Contains(name, "addon"))
			// A short key starts unrelated words.
			return len(key) >= minIdentityWord && strings.HasPrefix(name, key) || isPlugin
		})
	})
}

func (copies *Judge) isMostly(found *product) bool {
	code := []string{}
	for _, file := range copies.inventory() {
		if codeExtensions[path.Ext(file)] {
			code = append(code, file)
		}
	}
	sampled, matched := 0, 0
	for index, step := 0, max(1, len(code)/productSampleFiles); index < len(code); index += step {
		sampled++
		if other := copies.productOf(code[index], copies.text(code[index])); other != nil && other.name == found.name {
			matched++
		}
	}
	return matched*(productShare+1) > sampled*productShare
}

// namesProjectAsHolder keeps a file that the team wrote beside a copy and put its own name on.
func (copies *Judge) namesProjectAsHolder(file, text string) bool {
	_, words := copies.selfNames()
	return slices.ContainsFunc(holderNames(strings.Join(fileComments(file, text), "\n")), func(holder string) bool {
		return words[productName(holder)]
	})
}

// namesProjectInText tells whether a copy holds a note that the project signs with its own name, or a link to it.
// Copies can be megabytes long, so the patterns only run where the name occurs at all.
func (copies *Judge) namesProjectInText(text string) bool {
	if !strings.Contains(strings.ToLower(text), strings.ToLower(path.Base(copies.root))) {
		return false
	}
	signed := copies.signedNote()
	return copies.linksProject(text) || signed != nil && signed.MatchString(text)
}

// hasOtherScriptComment tells whether somebody commented a copy in a script that its product does not write.
func hasOtherScriptComment(text string) bool {
	for line := range strings.Lines(text) {
		if hasOtherScriptByte(line) && otherScriptComment.MatchString(line) {
			return true
		}
	}
	return false
}

// hasOtherScriptByte finds the bytes that every letter of those scripts starts with in UTF-8.
func hasOtherScriptByte(line string) bool {
	for index := range len(line) {
		if line[index] >= firstOtherScriptByte {
			return true
		}
	}
	return false
}

// signedNote matches a comment that begins with the name of the project, or returns nil for a name too short to tell.
func (copies *Judge) signedNote() *regexp.Regexp {
	index := copies.productFolders()
	name := path.Base(copies.root)
	if index.signed == nil && len(name) >= minIdentityWord {
		index.signed = regexp.MustCompile(`(?im)(?://|/\*|^[ \t]*\*|^[ \t]*#)[ \t*]*` + regexp.QuoteMeta(name) + `(?:[ \t]*:|[ \t\r]*$)`)
	}
	return index.signed
}

// linksProject tells whether a file sends its reader to the repository of this project: the team put its own words into
// the copy.
func (copies *Judge) linksProject(text string) bool {
	name := strings.ToLower(path.Base(copies.root))
	return slices.ContainsFunc(hostedSource.FindAllStringSubmatch(text, -1), func(link []string) bool {
		return strings.TrimSuffix(strings.ToLower(link[2]), ".git") == name
	})
}
