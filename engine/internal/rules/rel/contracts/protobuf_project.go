// Port of the Protobuf half of lib/performance/contracts/cli.ts.
package contracts

import (
	"path"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// movedProtobufRPCs are the RPCs that left one file for exactly one other file of the same folder, by origin.
func (f *formatRun) movedProtobufRPCs(unavailable func(file, reason string)) map[string]map[string]bool {
	type move struct {
		name                  string
		origins, destinations []string
	}
	evidence := jskit.NewMap[string, *move]()
	for _, file := range f.files {
		if !f.changedFile(file) {
			continue
		}
		source, readable := "", true
		if !f.run.deleted[file] {
			source, readable = f.read("new", file)
		}
		if !readable {
			unavailable(file, "Protobuf source is unavailable.")
			continue
		}
		previous := ""
		if f.baseline[file] {
			previous, readable = f.read("old", file)
		}
		if !readable {
			unavailable(file, "Protobuf baseline source is unavailable.")
			continue
		}
		existing, err := protobufRPCNames(previous)
		var current []string
		if err == nil {
			current, err = protobufRPCNames(source)
		}
		if err != nil {
			unavailable(file, err.Error())
			continue
		}
		before, after := jskit.NewSet(existing...), jskit.NewSet(current...)
		names := jskit.NewSet(existing...)
		for _, name := range current {
			names.Add(name)
		}
		for _, name := range names.Values() {
			presentBefore := before.Has(name)
			if presentBefore == after.Has(name) {
				continue
			}
			// A matching RPC in another source tree does not prove that the original contract moved.
			key := path.Dir(file) + "\x00" + name
			found, ok := evidence.Get(key)
			if !ok {
				found = &move{name: name}
				evidence.Set(key, found)
			}
			if presentBefore {
				found.origins = append(found.origins, file)
			} else {
				found.destinations = append(found.destinations, file)
			}
		}
	}
	moved := map[string]map[string]bool{}
	for _, key := range evidence.Keys() {
		found, _ := evidence.Get(key)
		if len(found.origins) != 1 || len(found.destinations) != 1 {
			continue
		}
		if moved[found.origins[0]] == nil {
			moved[found.origins[0]] = map[string]bool{}
		}
		moved[found.origins[0]][found.name] = true
	}
	return moved
}

func (f *formatRun) protobufFindings() []*rule.Finding {
	skipped := map[string]bool{}
	unavailable := func(file string, reason string) {
		f.incomplete = true
		if !skipped[file] {
			skipped[file] = true
			f.print("Skipped " + file + ": " + reason)
		}
	}
	moved := f.movedProtobufRPCs(unavailable)
	var findings []*rule.Finding
	for _, file := range f.files {
		if skipped[file] || !f.baseline[file] {
			continue
		}
		oldText, readable := f.read("old", file)
		if !readable {
			unavailable(file, "Protobuf baseline source is unavailable.")
			continue
		}
		newText := ""
		if !f.run.deleted[file] {
			if newText, readable = f.read("new", file); !readable {
				unavailable(file, "Protobuf source is unavailable.")
				continue
			}
		}
		affected := f.changedFile(file)
		read := func(side string, dependency string) (string, bool) {
			affected = affected || f.changedFile(dependency)
			return f.read(side, dependency)
		}
		var compared protoResult
		if err := contractPanic(func() { compared = compareProtobuf(oldText, newText, file, read, moved[file], f.exists) }); err != nil {
			if affected {
				unavailable(file, err.Error())
			}
			continue
		}
		if !affected {
			continue
		}
		f.compared[file] = true
		f.incomplete = f.incomplete || len(compared.unavailable) > 0
		for _, missing := range compared.unavailable {
			f.print("Protobuf import " + missing + " is unavailable for comparison in " + file + ".")
		}
		for _, finding := range compared.findings {
			finding.Set("file", file)
		}
		findings = append(findings, compared.findings...)
	}
	return findings
}
