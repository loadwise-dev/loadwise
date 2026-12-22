package yamlkit

import (
	"encoding/base64"
	"math"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// DumpDocument is the canonical JSON of a parsed document for the differential test against npm yaml
// (scripts/go-engine/yaml-tree-parity.mjs): every node with its kind, range, scalar type, source, tag, anchor and
// comments, and the errors and warnings with codes, positions and messages. Keys appear in a fixed order and a
// property that is unset (null, undefined, "" or false) is left out.
func DumpDocument(doc *Document) string {
	var out strings.Builder
	out.WriteString(`{"range":`)
	if doc.HasRange {
		writeRange3(&out, doc.Range)
	} else {
		out.WriteString("null")
	}
	writeStringProperty(&out, "comment", doc.Comment)
	writeStringProperty(&out, "commentBefore", doc.CommentBefore)
	out.WriteString(`,"directives":{"docStart":`)
	out.WriteString(strconv.FormatBool(doc.Directives.DocStart))
	out.WriteString(`,"docEnd":`)
	out.WriteString(strconv.FormatBool(doc.Directives.DocEnd))
	out.WriteString(`,"explicit":`)
	out.WriteString(strconv.FormatBool(doc.Directives.Yaml.Explicit))
	out.WriteString(`,"version":`)
	out.WriteString(jskit.JSONStringify(doc.Directives.Yaml.Version))
	out.WriteString(`,"tags":[`)
	for index, entry := range doc.Directives.tags {
		if index > 0 {
			out.WriteByte(',')
		}
		out.WriteString("[" + jskit.JSONStringify(entry.handle) + "," + jskit.JSONStringify(entry.prefix) + "]")
	}
	out.WriteString(`]},"errors":`)
	writeErrors(&out, doc.Errors)
	out.WriteString(`,"warnings":`)
	writeErrors(&out, doc.Warnings)
	out.WriteString(`,"contents":`)
	writeNode(&out, nodeItem(doc.Contents))
	out.WriteByte('}')
	return out.String()
}

func writeRange3(out *strings.Builder, rng [3]int) {
	out.WriteString("[" + strconv.Itoa(rng[0]) + "," + strconv.Itoa(rng[1]) + "," + strconv.Itoa(rng[2]) + "]")
}

func writeErrors(out *strings.Builder, errorList []*YAMLError) {
	out.WriteByte('[')
	for index, yamlError := range errorList {
		if index > 0 {
			out.WriteByte(',')
		}
		out.WriteString(`{"name":` + jskit.JSONStringify(string(yamlError.Name)) + `,"code":` + jskit.JSONStringify(string(yamlError.Code)) +
			`,"message":` + jskit.JSONStringify(yamlError.Message) +
			`,"pos":[` + strconv.Itoa(yamlError.Pos[0]) + "," + strconv.Itoa(yamlError.Pos[1]) + "]")
		if yamlError.HasLinePos {
			out.WriteString(`,"linePos":[`)
			for position := 0; position < 2; position++ {
				if position > 0 {
					out.WriteByte(',')
				}
				out.WriteString(`{"line":` + strconv.Itoa(yamlError.LinePos[position].Line) + `,"col":` + strconv.Itoa(yamlError.LinePos[position].Column) + "}")
			}
			out.WriteByte(']')
		}
		out.WriteByte('}')
	}
	out.WriteByte(']')
}

func writeStringProperty(out *strings.Builder, name string, value string) {
	if value != "" {
		out.WriteString(`,"` + name + `":` + jskit.JSONStringify(value))
	}
}

func writeCommon(out *strings.Builder, base *NodeBase) {
	if base.HasRange {
		out.WriteString(`,"range":`)
		writeRange3(out, base.Range)
	}
	writeStringProperty(out, "tag", base.Tag)
	writeStringProperty(out, "anchor", base.Anchor)
	writeStringProperty(out, "comment", base.Comment)
	writeStringProperty(out, "commentBefore", base.CommentBefore)
	if base.SpaceBefore {
		out.WriteString(`,"spaceBefore":true`)
	}
}

func writeNode(out *strings.Builder, item Item) {
	switch typed := item.(type) {
	case nil:
		out.WriteString("null")
	case *Scalar:
		out.WriteString(`{"k":"scalar","value":`)
		writeScalarValue(out, typed.Value)
		out.WriteString(`,"source":` + jskit.JSONStringify(typed.Source))
		if typed.Type != "" {
			out.WriteString(`,"type":` + jskit.JSONStringify(string(typed.Type)))
		}
		writeStringProperty(out, "format", typed.Format)
		if typed.MinFractionDigits != 0 {
			out.WriteString(`,"minFractionDigits":` + strconv.Itoa(typed.MinFractionDigits))
		}
		writeCommon(out, &typed.NodeBase)
		out.WriteByte('}')
	case *Alias:
		out.WriteString(`{"k":"alias","source":` + jskit.JSONStringify(typed.Source))
		writeCommon(out, &typed.NodeBase)
		out.WriteByte('}')
	case *Map:
		class := "map"
		if typed.Class == MapClassSet {
			class = "set"
		}
		out.WriteString(`{"k":"map","class":"` + class + `","flow":` + strconv.FormatBool(typed.Flow))
		writeCommon(out, &typed.NodeBase)
		out.WriteString(`,"items":[`)
		for index, pair := range typed.Items {
			if index > 0 {
				out.WriteByte(',')
			}
			writeNode(out, pair)
		}
		out.WriteString("]}")
	case *Seq:
		class := "seq"
		if typed.Class == SeqClassOMap {
			class = "omap"
		}
		out.WriteString(`{"k":"seq","class":"` + class + `","flow":` + strconv.FormatBool(typed.Flow))
		writeCommon(out, &typed.NodeBase)
		out.WriteString(`,"items":[`)
		for index, child := range typed.Items {
			if index > 0 {
				out.WriteByte(',')
			}
			writeNode(out, child)
		}
		out.WriteString("]}")
	case *Pair:
		out.WriteString(`{"k":"pair","key":`)
		writeNode(out, nodeItem(typed.Key))
		out.WriteString(`,"value":`)
		writeNode(out, nodeItem(typed.Value))
		out.WriteByte('}')
	}
}

// writeScalarValue writes a Scalar value with its JavaScript type.
func writeScalarValue(out *strings.Builder, value any) {
	switch typed := value.(type) {
	case nil:
		out.WriteString(`{"t":"null"}`)
	case bool:
		out.WriteString(`{"t":"bool","v":` + strconv.FormatBool(typed) + "}")
	case float64:
		out.WriteString(`{"t":"num","v":` + jskit.JSONStringify(jskit.NumberToString(typed)) + "}")
	case string:
		out.WriteString(`{"t":"str","v":` + jskit.JSONStringify(typed) + "}")
	case MergeKey:
		out.WriteString(`{"t":"symbol","v":"<<"}`)
	case []byte:
		out.WriteString(`{"t":"bytes","v":` + jskit.JSONStringify(base64.StdEncoding.EncodeToString(typed)) + "}")
	case Timestamp:
		if math.IsNaN(float64(typed)) {
			out.WriteString(`{"t":"date","v":"Invalid Date"}`)
		} else {
			out.WriteString(`{"t":"date","v":` + jskit.JSONStringify(jskitISOString(float64(typed))) + "}")
		}
	}
}

// DumpJS is the canonical JSON of a value `toJS` returned (or of its error), for the same test.
func DumpJS(value any, err error) string {
	if err != nil {
		return `{"error":` + jskit.JSONStringify(err.Error()) + "}"
	}
	var out strings.Builder
	writeJS(&out, value)
	return out.String()
}

func writeJS(out *strings.Builder, value any) { writeJSAt(out, value, 0) }

func writeJSAt(out *strings.Builder, value any, depth int) {
	if depth > 40 {
		out.WriteString(`{"deep":true}`)
		return
	}
	switch typed := value.(type) {
	case []any:
		out.WriteString(`{"a":[`)
		for index, item := range typed {
			if index > 0 {
				out.WriteByte(',')
			}
			writeJSAt(out, item, depth+1)
		}
		out.WriteString("]}")
	case *Object:
		out.WriteString(`{"o":[`)
		for index, key := range typed.Keys() {
			if index > 0 {
				out.WriteByte(',')
			}
			item, _ := typed.Get(key)
			out.WriteString("[" + jskit.JSONStringify(key) + ",")
			writeJSAt(out, item, depth+1)
			out.WriteByte(']')
		}
		out.WriteString("]}")
	case *JSMap:
		out.WriteString(`{"m":[`)
		for index, entry := range typed.Entries {
			if index > 0 {
				out.WriteByte(',')
			}
			out.WriteByte('[')
			writeJSAt(out, entry.Key, depth+1)
			out.WriteByte(',')
			writeJSAt(out, entry.Value, depth+1)
			out.WriteByte(']')
		}
		out.WriteString("]}")
	case *JSSet:
		out.WriteString(`{"s":[`)
		for index, entry := range typed.Values {
			if index > 0 {
				out.WriteByte(',')
			}
			writeJSAt(out, entry, depth+1)
		}
		out.WriteString("]}")
	default:
		writeScalarValue(out, value)
	}
}
