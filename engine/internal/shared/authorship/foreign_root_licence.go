package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var (
	// A header that keeps its terms in the root of its repository, in a file that it names in full.
	rootLicenceReference = regexp.MustCompile(`(?i)\b(LICEN[CS]E\.[a-z]+)[\s*]+(?:file[\s*]+)?in[\s*]+(?:the[\s*]+)?` +
		`(?:(?:project|repository)(?:['’]s)?[\s*]+root|root[\s*]+(?:directory[\s*]+)?of[\s*]+(?:the|this)[\s*]+(?:project|repository))\b`)
	// Contributors sign their own files of an open project, so only a company's notice speaks of another repository.
	companyCopyright = regexp.MustCompile(`(?i)copyright[^\r\n]*\b(?:corporation|inc|gmbh|ltd|llc)\b`)
)

// An extension starts a module of its own from a few files of an editor and keeps their headers, but a module that is
// copied whole arrives as several files and fills its folder.
const minModuleFiles = 3

// The licence that a header names by a title of its own, which the licence in the root can be compared with.
const sourceAvailableTitle = "business source license"

// pointsAtForeignRoot tells whether a header sends its reader to a licence file that the root of this repository does not
// have, while the licence that is there is another one or belongs to somebody else. The header then speaks of the
// repository that the file came from.
func (copies *Judge) pointsAtForeignRoot(file string, comments []string) bool {
	header := strings.Join(comments, "\n")
	// Text searches cost far less than the pattern, which most headers cannot match.
	if !strings.Contains(header, "root") {
		return false
	}
	reference := rootLicenceReference.FindStringSubmatch(header)
	if reference == nil || !companyCopyright.MatchString(header) || isLocalWork(licenseClause.ReplaceAllString(header, "")) || copies.hasRootFile(reference[1]) {
		return false
	}
	license := copies.rootLicense()
	holders := holderNames(header)
	if license == "" || len(holders) == 0 || slices.ContainsFunc(holders, func(holder string) bool { return copies.signsProject(holder, license) }) {
		return false
	}
	if strings.Contains(strings.ToLower(header), sourceAvailableTitle) {
		return !strings.Contains(strings.ToLower(license), sourceAvailableTitle)
	}
	// The text of the Apache licence or the GPL names no owner, so it does not say whose project this is.
	return len(licenseHolders(license)) > 0 && copies.isSignedModule(path.Dir(file), holders)
}

func (copies *Judge) hasRootFile(name string) bool {
	return slices.ContainsFunc(copies.filesIn("."), func(file string) bool { return strings.EqualFold(file, name) })
}

// isSignedModule tells whether most scripts in folder, and several of them, carry a header that names one of holders,
// and none of those uses a file without it.
func (copies *Judge) isSignedModule(folder string, holders []string) bool {
	key := folder + "\n" + strings.Join(holders, "\n")
	known, checked := copies.signedModules[key]
	if !checked {
		known = copies.readSignedModule(folder, holders)
		copies.signedModules[key] = known
	}
	return known
}

func (copies *Judge) readSignedModule(folder string, holders []string) bool {
	scripts, signed := 0, 0
	for _, name := range copies.filesIn(folder) {
		if !slices.Contains(scriptExtensions, path.Ext(name)) {
			continue
		}
		scripts++
		file := path.Join(folder, name)
		text := copies.text(file)
		if !isSignedBy(file, text, holders) {
			continue
		}
		signed++
		if copies.importsUnsigned(folder, text, holders) {
			return false
		}
	}
	return signed >= minModuleFiles && signed*2 > scripts
}

func isSignedBy(file, text string, holders []string) bool {
	return slices.ContainsFunc(holderNames(strings.Join(fileComments(file, text), "\n")), func(holder string) bool { return slices.Contains(holders, holder) })
}

// importsUnsigned tells whether a script in folder uses a file of the project that somebody else signs, or nobody. The
// project then builds on the script, whoever wrote its first version.
func (copies *Judge) importsUnsigned(folder, text string, holders []string) bool {
	return slices.ContainsFunc(quotedImport.FindAllStringSubmatch(text, -1), func(match []string) bool {
		if !strings.HasPrefix(match[1], ".") {
			return false
		}
		file := copies.importedScript(path.Join(folder, match[1]))
		return file == "" || !isSignedBy(file, copies.text(file), holders)
	})
}

// importedScript returns the script that an import without an extension, or with that of the build, stands for.
func (copies *Judge) importedScript(target string) string {
	stem := target
	if slices.Contains(scriptExtensions, path.Ext(target)) {
		stem = strings.TrimSuffix(target, path.Ext(target))
	}
	for _, base := range []string{stem, target + "/index"} {
		for _, extension := range scriptExtensions {
			if copies.files.FileExists(copies.root + "/" + base + extension) {
				return base + extension
			}
		}
	}
	return ""
}

// signsProject tells whether holder is the party behind this project: its licence or manifest names it, or it signs most
// of the scripts.
func (copies *Judge) signsProject(holder, license string) bool {
	identity := copies.identity()
	name, _, _ := strings.Cut(holder, " ")
	return strings.Contains(strings.ToLower(license), name) || identity.names[productName(holder)] || identity.ownsWord(holder) ||
		identity.census[holder] >= minHouseFiles && identity.census[holder]*2 > identity.sample
}

func (copies *Judge) rootLicense() string {
	for _, name := range rootLicenses {
		if text := copies.text(name); text != "" {
			return text
		}
	}
	return ""
}
