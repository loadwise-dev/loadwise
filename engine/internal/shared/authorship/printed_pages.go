package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	// Fewer fixed lines are also shared by files that nobody printed with the script.
	minPrintedLines = 6
	// A shorter name is a word that unrelated scripts carry.
	minPrintedName = 6
)

var (
	printedLiteral = regexp.MustCompile(`(?m)^[ \t]*print\([ \t]*(?:'([^'\\\n]*)'|"([^"\\\n]*)")[ \t]*\)`)
	goFileWrite    = regexp.MustCompile(`(?m)^[^/"\n]*(?:(?:ioutil|os)\.WriteFile|os\.Create)\([ \t]*"([^"\n]+)"`)
	// Such a file is no part of a build. It is only run by itself, as go generate does.
	goStandalone = regexp.MustCompile(`(?m)^//(?:go:build| ?\+build) ignore\b`)
	goGenerator  = regexp.MustCompile(`^gen(?:erate|erator)?(?:[_-]\w*)?\.go$`)
	// A program that asks whether the page exists starts one that people then write.
	goStartsPage = regexp.MustCompile(`\b(?:os\.IsNotExist|\w+\.ErrNotExist|os\.O_EXCL)\b`)
)

// isPrintedPage recognises the output of generate-emoji-picker.py in emoji-picker.html: the script is named after the
// page, and the page begins, ends and runs through with the lines that it prints.
func (copies *Judge) isPrintedPage(file, text string) bool {
	name := strings.TrimSuffix(path.Base(file), path.Ext(file))
	if len(name) < minPrintedName {
		return false
	}
	return slices.ContainsFunc(copies.pythonScripts(), func(script string) bool {
		return strings.Contains(path.Base(script), name) && printsAll(copies.text(script), text)
	})
}

func (copies *Judge) pythonScripts() []string {
	if copies.python == nil {
		copies.python = []string{}
		for _, file := range copies.inventory() {
			if path.Ext(file) == ".py" {
				copies.python = append(copies.python, file)
			}
		}
	}
	return copies.python
}

func printsAll(script, page string) bool {
	printed := []string{}
	distinct := make(map[string]bool)
	for _, match := range printedLiteral.FindAllStringSubmatch(script, -1) {
		if line := strings.TrimSpace(match[1] + match[2]); line != "" {
			printed = append(printed, line)
			distinct[line] = true
		}
	}
	if len(distinct) < minPrintedLines {
		return false
	}
	lines := strings.Split(strings.TrimSpace(page), "\n")
	if strings.TrimSpace(lines[0]) != printed[0] || strings.TrimSpace(lines[len(lines)-1]) != printed[len(printed)-1] {
		return false
	}
	return pageTemplate{fixed: printed}.renders(page)
}

// isWrittenByGoScript reads the Go programs that are named for generating: they write their pages by a literal path,
// relative to their own folder. A program that also reads the page only updates a part of it, such as a version.
func (copies *Judge) isWrittenByGoScript(file string) bool {
	return slices.ContainsFunc(copies.goGenerators(), func(written string) bool { return written == file })
}

func (copies *Judge) goGenerators() []string {
	if copies.goWritten != nil {
		return copies.goWritten
	}
	copies.goWritten = []string{}
	for _, script := range copies.inventory() {
		if !goGenerator.MatchString(path.Base(script)) || testTooling.MatchString(script) {
			continue
		}
		code := copies.text(script)
		if !goStandalone.MatchString(code) || goStartsPage.MatchString(code) {
			continue
		}
		for _, match := range goFileWrite.FindAllStringSubmatch(code, -1) {
			if strings.Count(code, `"`+match[1]+`"`) == 1 {
				copies.goWritten = append(copies.goWritten, path.Join(path.Dir(script), match[1]))
			}
		}
	}
	return copies.goWritten
}

// isFilledTemplate recognises report.html beside report-template.html, which a generator script of the project names and
// fills in.
func (copies *Judge) isFilledTemplate(file, text string) bool {
	extension := path.Ext(file)
	name := strings.TrimSuffix(path.Base(file), extension)
	for _, template := range []string{name + "-template" + extension, name + "_template" + extension, name + ".template" + extension} {
		if copies.besides(file, template) {
			return copies.templateFile(path.Join(path.Dir(file), template)).renders(text) && copies.generatorNames(template)
		}
	}
	return false
}

func (copies *Judge) generatorNames(template string) bool {
	return slices.ContainsFunc(copies.inventory(), func(script string) bool {
		extension := path.Ext(script)
		if extension != ".py" && !isScript(script) || !strings.Contains(path.Base(script), "gen") || testTooling.MatchString(script) {
			return false
		}
		code := copies.text(script)
		return strings.Contains(code, template) && writesFile.MatchString(code) && !startsPage.MatchString(code)
	})
}
