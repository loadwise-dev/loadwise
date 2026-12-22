// yaml-dump is a development tool, never linked into loadwise-engine: it prints what the yamlkit lexer and
// CST parser produce for each file as one JSON line, in the canonical form scripts/go-engine/yaml-parity.mjs
// builds from the npm yaml 2.9.1 sources.
//
//	yaml-dump --list <file>      one path per line; prints "<path>\t<json>" per file
//	yaml-dump <path>...          the same for the paths given
//	--out <file>                 writes there instead of standard output
//
// A file that is not valid UTF-8 is reported as {"skipped":"invalid utf-8"}: JS would decode it with
// replacement characters and the byte offsets could not be compared.
package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

// listedPaths reads the paths of a --list file, one per line.
func listedPaths(listFile string) ([]string, error) {
	listed, err := os.ReadFile(listFile)
	if err != nil {
		return nil, err
	}
	var paths []string
	for line := range strings.SplitSeq(string(listed), "\n") {
		if line = strings.TrimRight(line, "\r"); line != "" {
			paths = append(paths, line)
		}
	}
	return paths, nil
}

func main() {
	var paths []string
	output := os.Stdout
	arguments := os.Args[1:]
	for index := 0; index < len(arguments); index++ {
		if arguments[index] == "--list" && index+1 < len(arguments) {
			index++
			listed, err := listedPaths(arguments[index])
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
			paths = append(paths, listed...)
			continue
		}
		if arguments[index] == "--out" && index+1 < len(arguments) {
			index++
			created, err := os.Create(arguments[index])
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
			defer created.Close()
			output = created
			continue
		}
		paths = append(paths, arguments[index])
	}
	writer := bufio.NewWriterSize(output, 1<<20)
	defer writer.Flush()
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(writer, "%s\t{\"skipped\":%s}\n", path, quote("unreadable"))
			continue
		}
		if !utf8.Valid(content) {
			fmt.Fprintf(writer, "%s\t{\"skipped\":%s}\n", path, quote("invalid utf-8"))
			continue
		}
		fmt.Fprintf(writer, "%s\t%s\n", path, dumpSource(string(content)))
	}
}
