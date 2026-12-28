package analysismodule

import (
	"path"
	"slices"
	"strings"
)

var (
	storybookCommands = map[string]bool{"storybook": true, "sb": true, "start-storybook": true, "build-storybook": true}
	// storybookFiles are the modules Storybook loads by name from its configuration folder.
	storybookFiles = []string{"main", "preview", "manager"}
)

// storybookConfigFiles are the files a package script makes Storybook load from a folder it names, as in
// `storybook dev --config-dir config`. The usual .storybook folder needs no such option.
func storybookConfigFiles(directory string, scripts []any) []string {
	var files []string
	for _, value := range scripts {
		script, _ := value.(string)
		for _, command := range commandSeparator.Split(script, -1) {
			words := strings.Fields(command)
			if len(words) > 0 && words[0] == "cd" {
				// What follows no longer runs in the folder of the package.
				break
			}
			if folder := storybookConfigFolder(words); folder != "" {
				files = append(files, storybookFilesIn(path.Join(directory, folder))...)
			}
		}
	}
	return files
}

// storybookConfigFolder is the folder after --config-dir or -c of a command that runs Storybook.
func storybookConfigFolder(words []string) string {
	start := slices.IndexFunc(words, func(word string) bool { return storybookCommands[word] })
	if start < 0 {
		return ""
	}
	for index, word := range words[start+1:] {
		option, folder, assigned := strings.Cut(word, "=")
		if option != "--config-dir" && option != "-c" {
			continue
		}
		if next := start + index + 2; !assigned && next < len(words) {
			folder = words[next]
		}
		folder = strings.Trim(folder, `"'`)
		if strings.HasPrefix(folder, "-") || strings.Contains(folder, "$") || platformIsAbsolute(folder) {
			return ""
		}
		return folder
	}
	return ""
}

func storybookFilesIn(folder string) []string {
	files := make([]string, 0, len(storybookFiles)*len(sourceExtensions))
	for _, name := range storybookFiles {
		for _, extension := range sourceExtensions {
			files = append(files, path.Join(folder, name+extension))
		}
	}
	return files
}
