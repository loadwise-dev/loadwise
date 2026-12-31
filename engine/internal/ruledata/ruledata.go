// Package ruledata is the one hand-edited source of the rule data: ids, impacts, descriptions, the default visibility
// policy and the fix examples. The Go engine embeds these files and the Node side reads the same files from the
// package. Each file is decoded on first use, so a command pays only for the tables it needs.
package ruledata

import (
	"embed"
	"encoding/json"
	"sync"
)

//go:embed policy.json rules/*.json examples/*.json
var files embed.FS

// Raw is the text of one data file, such as "rules/security.json".
func Raw(name string) []byte {
	raw, err := files.ReadFile(name)
	if err != nil {
		panic("ruledata: " + err.Error())
	}
	return raw
}

func lazy[T any](name string) func() *T {
	return sync.OnceValue(func() *T {
		parsed := new(T)
		if err := json.Unmarshal(Raw(name), parsed); err != nil {
			panic("ruledata: " + name + ": " + err.Error())
		}
		return parsed
	})
}
