package authorship

import (
	"path"
	"slices"
	"strings"
)

// noticedFile is a file with the holders that its header names.
type noticedFile struct {
	file    string
	holders []string
}

// isHouseOutside tells whether one of holders signs many files of a language outside folder. The census of the project
// reads only scripts, so in other languages this tells the team's own notice from that of a library.
func (copies *Judge) isHouseOutside(folder, extension string, holders []string) bool {
	if len(holders) == 0 {
		return false
	}
	outside, signed := 0, 0
	for _, noticed := range copies.noticesIn(extension) {
		if folder != "" && strings.HasPrefix(noticed.file, folder+"/") {
			continue
		}
		outside++
		if slices.ContainsFunc(noticed.holders, func(holder string) bool { return slices.Contains(holders, holder) }) {
			signed++
		}
	}
	return signed >= minHouseFiles && signed*houseShare >= outside
}

// noticesIn reads a sample of the files of one language once.
func (copies *Judge) noticesIn(extension string) []noticedFile {
	if known, read := copies.notices[extension]; read {
		return known
	}
	files := []string{}
	for _, file := range copies.inventory() {
		if strings.HasSuffix(file, extension) && !vendorPath.MatchString(file) {
			files = append(files, file)
		}
	}
	noticed := []noticedFile{}
	step := max(1, len(files)/censusFiles)
	for index := 0; index < len(files); index += step {
		notice := strings.Join(fileComments(files[index], copies.text(files[index])), "\n")
		noticed = append(noticed, noticedFile{files[index], holderNames(notice)})
	}
	copies.notices[extension] = noticed
	return noticed
}

// libraryUnit returns the folder of one library in the first folder for libraries above file, or "".
func libraryUnit(file string) string {
	place := libraryPath.FindStringIndex(file)
	if place == nil {
		return ""
	}
	name, _, found := strings.Cut(file[place[1]:], "/")
	if !found {
		return ""
	}
	return path.Join(file[:place[1]], name)
}
