package yamlkit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

type parityInput struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// TestTreeParityBatch parses the inputs of $YAMLKIT_PARITY_DIR/inputs.json and writes the SHA-256 of the canonical
// dumps of three views of each input to go.json; the Node side compares them with npm yaml. With
// $YAMLKIT_PARITY_ONLY set to an input index it writes the full dumps of that input to go-one.json. It is skipped
// when YAMLKIT_PARITY_DIR is not set.
func TestTreeParityBatch(t *testing.T) {
	directory := os.Getenv("YAMLKIT_PARITY_DIR")
	if directory == "" {
		t.Skip("YAMLKIT_PARITY_DIR is not set")
	}
	raw, err := os.ReadFile(filepath.Join(directory, "inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inputs []parityInput
	if err := json.Unmarshal(raw, &inputs); err != nil {
		t.Fatal(err)
	}
	if only := os.Getenv("YAMLKIT_PARITY_ONLY"); only != "" {
		index, _ := strconv.Atoi(only)
		views := dumpViews(inputs[index].Source)
		text := `{"all":` + views[0] + `,"single":` + views[1] + `,"noPretty":` + views[2] + "}"
		if err := os.WriteFile(filepath.Join(directory, "go-one.json"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	var out strings.Builder
	out.WriteString("[")
	for index, input := range inputs {
		if index > 0 {
			out.WriteString(",\n")
		}
		views := dumpViews(input.Source)
		out.WriteString(`{"name":` + jskit.JSONStringify(input.Name))
		for position, name := range []string{"all", "single", "noPretty"} {
			sum := sha256.Sum256([]byte(views[position]))
			out.WriteString(`,"` + name + `":"` + hex.EncodeToString(sum[:]) + `"`)
		}
		out.WriteString("}")
	}
	out.WriteString("]")
	if err := os.WriteFile(filepath.Join(directory, "go.json"), []byte(out.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// dumpViews returns the dumps of parseAllDocuments, parseDocument and parseAllDocuments without pretty errors.
func dumpViews(source string) [3]string {
	var all strings.Builder
	stream := ParseAllDocuments(source, nil)
	all.WriteString(`{"empty":` + boolText(stream.Empty) + `,"docs":[`)
	for index, doc := range stream.Documents {
		if index > 0 {
			all.WriteByte(',')
		}
		all.WriteString(`{"doc":` + DumpDocument(doc))
		all.WriteString(`,"js":` + dumpJSOf(doc) + "}")
	}
	all.WriteString("]")
	if stream.Empty {
		all.WriteString(`,"comment":` + jskit.JSONStringify(stream.Comment) + `,"errors":`)
		writeErrors(&all, stream.Errors)
		all.WriteString(`,"warnings":`)
		writeErrors(&all, stream.Warnings)
	}
	all.WriteString("}")
	var single strings.Builder
	document := ParseDocument(source, nil)
	single.WriteString(`{"doc":` + DumpDocument(document) + `,"js":` + dumpJSOf(document) + "}")
	var lenient strings.Builder
	options := NewOptions()
	options.PrettyErrors = false
	lenient.WriteByte('[')
	for index, doc := range ParseAllDocuments(source, options).Documents {
		if index > 0 {
			lenient.WriteByte(',')
		}
		lenient.WriteString(DumpDocument(doc))
	}
	lenient.WriteByte(']')
	return [3]string{all.String(), single.String(), lenient.String()}
}

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

// dumpJSOf is the dump of toJS for a document without errors; the stringified key of a collection used as a map key
// is not ported, and a document with errors is not converted by the callers of the engine.
func dumpJSOf(doc *Document) string {
	if len(doc.Errors) > 0 {
		return `{"skipped":true}`
	}
	value, err := doc.ToJS(nil)
	return DumpJS(value, err)
}
