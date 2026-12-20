// Port of node_modules/yaml/dist/schema/{Schema,tags,common/*,core/*,yaml-1.1/{merge,omap,pairs,set,binary,timestamp}}.js
// (npm yaml 2.9.1): the core schema with the known tags, parse side only.
package yamlkit

import (
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

type tagDefault int

const (
	defaultNever tagDefault = iota
	defaultAlways
	defaultAtKey // the JS 'key'
)

type nodeClass int

const (
	nodeClassDefault nodeClass = iota
	nodeClassSet
	nodeClassOMap
)

// Tag is one entry of a schema. A scalar tag resolves a string; a collection tag (Collection "map" or "seq")
// post-processes the composed collection.
type Tag struct {
	Tag        string
	Collection string
	Default    tagDefault
	Test       *regexp.Regexp
	Format     string

	nodeClass         nodeClass
	resolveScalar     func(text string, onError func(message string), options *Options) (*Scalar, error)
	resolveCollection func(collection Node, onError func(message string)) Node
}

// Schema is the tag set of a document.
type Schema struct {
	Name      string
	Tags      []*Tag
	KnownTags map[string]*Tag
	// stringTag is the failsafe string tag, `schema[SCALAR]`.
	stringTag *Tag
}

func scalarOf(value any) func(string, func(string), *Options) (*Scalar, error) {
	return func(string, func(string), *Options) (*Scalar, error) { return NewScalar(value), nil }
}

var (
	mapTag = &Tag{
		Collection: "map", Default: defaultAlways, Tag: MapTag,
		resolveCollection: func(collection Node, onError func(string)) Node {
			if !IsMap(collection) {
				onError("Expected a mapping for this tag")
			}
			return collection
		},
	}
	seqTag = &Tag{
		Collection: "seq", Default: defaultAlways, Tag: SeqTag,
		resolveCollection: func(collection Node, onError func(string)) Node {
			if !IsSeq(collection) {
				onError("Expected a sequence for this tag")
			}
			return collection
		},
	}
	stringTag = &Tag{
		Default: defaultAlways, Tag: StringTag,
		resolveScalar: func(text string, _ func(string), _ *Options) (*Scalar, error) { return NewScalar(text), nil },
	}
	nullTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:null",
		Test:          regexp.MustCompile(`^(?:~|[Nn]ull|NULL)?$`),
		resolveScalar: scalarOf(nil),
	}
	boolTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:bool",
		Test: regexp.MustCompile(`^(?:[Tt]rue|TRUE|[Ff]alse|FALSE)$`),
		resolveScalar: func(text string, _ func(string), _ *Options) (*Scalar, error) {
			return NewScalar(text[0] == 't' || text[0] == 'T'), nil
		},
	}
	intOctTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:int", Format: "OCT",
		Test:          regexp.MustCompile(`^0o[0-7]+$`),
		resolveScalar: intResolver(2, 8),
	}
	intTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:int",
		Test:          regexp.MustCompile(`^[-+]?[0-9]+$`),
		resolveScalar: intResolver(0, 10),
	}
	intHexTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:int", Format: "HEX",
		Test:          regexp.MustCompile(`^0x[0-9a-fA-F]+$`),
		resolveScalar: intResolver(2, 16),
	}
	floatNaNTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:float",
		Test: regexp.MustCompile(`^(?:[-+]?\.(?:inf|Inf|INF)|\.nan|\.NaN|\.NAN)$`),
		resolveScalar: func(text string, _ func(string), _ *Options) (*Scalar, error) {
			switch {
			case strings.ToLower(text[len(text)-3:]) == "nan":
				return NewScalar(math.NaN()), nil
			case text[0] == '-':
				return NewScalar(math.Inf(-1)), nil
			}
			return NewScalar(math.Inf(1)), nil
		},
	}
	floatExpTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:float", Format: "EXP",
		Test: regexp.MustCompile(`^[-+]?(?:\.[0-9]+|[0-9]+(?:\.[0-9]*)?)[eE][-+]?[0-9]+$`),
		resolveScalar: func(text string, _ func(string), _ *Options) (*Scalar, error) {
			number, _ := jskit.ParseFloat(text)
			return NewScalar(number), nil
		},
	}
	floatTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:float",
		Test: regexp.MustCompile(`^[-+]?(?:\.[0-9]+|[0-9]+\.[0-9]*)$`),
		resolveScalar: func(text string, _ func(string), _ *Options) (*Scalar, error) {
			number, _ := jskit.ParseFloat(text)
			node := NewScalar(number)
			dot := strings.IndexByte(text, '.')
			if dot != -1 && text[len(text)-1] == '0' {
				node.MinFractionDigits = len(text) - dot - 1
			}
			return node, nil
		},
	}
	mergeTag = &Tag{
		Default: defaultAtKey, Tag: "tag:yaml.org,2002:merge",
		Test: regexp.MustCompile(`^<<$`),
		resolveScalar: func(string, func(string), *Options) (*Scalar, error) {
			return &Scalar{Value: MergeKey{}, IsMergeKey: true}, nil
		},
	}
	binaryTag = &Tag{
		Tag: "tag:yaml.org,2002:binary",
		resolveScalar: func(text string, _ func(string), _ *Options) (*Scalar, error) {
			return NewScalar(decodeBase64Leniently(text)), nil
		},
	}
	omapTag = &Tag{
		Collection: "seq", Tag: "tag:yaml.org,2002:omap", nodeClass: nodeClassOMap,
		resolveCollection: func(collection Node, onError func(string)) Node {
			resolved := resolvePairs(collection, onError)
			seen := []any{}
			if seq := AsSeq(resolved); seq != nil {
				for _, item := range seq.Items {
					pair, _ := item.(*Pair)
					if pair == nil {
						continue
					}
					if scalar := AsScalar(pair.Key); scalar != nil {
						duplicate := false
						for _, previous := range seen {
							if sameValueZero(previous, scalar.Value) {
								duplicate = true
								break
							}
						}
						if duplicate {
							onError("Ordered maps must not include duplicate keys: " + jsString(scalar.Value))
						} else {
							seen = append(seen, scalar.Value)
						}
					}
				}
				// Object.assign(new YAMLOMap(), pairs): a new node with the own properties of the sequence.
				copied := *seq
				copied.Class = SeqClassOMap
				copied.Tag = "tag:yaml.org,2002:omap"
				copied.Items = append([]Item(nil), seq.Items...)
				return &copied
			}
			return resolved
		},
	}
	pairsTag = &Tag{
		Collection: "seq", Tag: "tag:yaml.org,2002:pairs",
		resolveCollection: func(collection Node, onError func(string)) Node { return resolvePairs(collection, onError) },
	}
	setTag = &Tag{
		Collection: "map", Tag: "tag:yaml.org,2002:set", nodeClass: nodeClassSet,
		resolveCollection: func(collection Node, onError func(string)) Node {
			if !IsMap(collection) {
				onError("Expected a mapping for this tag")
				return collection
			}
			mapNode := AsMap(collection)
			if !HasAllNullValues(mapNode, true) {
				onError("Set items must all have null values")
				return collection
			}
			copied := *mapNode
			copied.Class = MapClassSet
			copied.Items = append([]*Pair(nil), mapNode.Items...)
			return &copied
		},
	}
	timestampTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:timestamp",
		Test:          timestampPattern,
		resolveScalar: resolveTimestamp,
	}

	coreTags      = []*Tag{mapTag, seqTag, stringTag, nullTag, boolTag, intOctTag, intTag, intHexTag, floatNaNTag, floatExpTag, floatTag}
	coreKnownTags = map[string]*Tag{
		"tag:yaml.org,2002:binary":    binaryTag,
		"tag:yaml.org,2002:merge":     mergeTag,
		"tag:yaml.org,2002:omap":      omapTag,
		"tag:yaml.org,2002:pairs":     pairsTag,
		"tag:yaml.org,2002:set":       setTag,
		"tag:yaml.org,2002:timestamp": timestampTag,
	}
)

// newSchema is `new Schema({ resolveKnownTags: true, schema: 'core', merge })`.
func newSchema(merge bool) *Schema {
	tags := append([]*Tag(nil), coreTags...)
	if merge {
		tags = append(tags, mergeTag)
	}
	return &Schema{Name: "core", Tags: tags, KnownTags: coreKnownTags, stringTag: stringTag}
}

func intResolver(offset, radix int) func(string, func(string), *Options) (*Scalar, error) {
	return func(text string, _ func(string), _ *Options) (*Scalar, error) {
		number, _ := jskit.ParseInt(text[offset:], radix)
		return NewScalar(number), nil
	}
}

// resolvePairs is `resolvePairs(seq, onError)` of pairs.js.
func resolvePairs(collection Node, onError func(string)) Node {
	seq := AsSeq(collection)
	if seq == nil {
		onError("Expected a sequence for this tag")
		return collection
	}
	for index, item := range seq.Items {
		if _, isPair := item.(*Pair); isPair {
			continue
		}
		if mapItem := AsMap(item); mapItem != nil {
			if len(mapItem.Items) > 1 {
				onError("Each pair must have its own sequence indicator")
			}
			var pair *Pair
			if len(mapItem.Items) > 0 {
				pair = mapItem.Items[0]
			} else {
				pair = &Pair{Key: NewScalar(nil)}
			}
			if mapItem.CommentBefore != "" {
				keyBase := pair.Key.Base()
				if keyBase.CommentBefore != "" {
					keyBase.CommentBefore = mapItem.CommentBefore + "\n" + keyBase.CommentBefore
				} else {
					keyBase.CommentBefore = mapItem.CommentBefore
				}
			}
			if mapItem.Comment != "" {
				commentNode := pair.Value
				if commentNode == nil {
					commentNode = pair.Key
				}
				base := commentNode.Base()
				if base.Comment != "" {
					base.Comment = mapItem.Comment + "\n" + base.Comment
				} else {
					base.Comment = mapItem.Comment
				}
			}
			seq.Items[index] = pair
			continue
		}
		node, _ := item.(Node)
		seq.Items[index] = &Pair{Key: node}
	}
	return collection
}

// sameValueZero is the equality of Map keys and `Array.prototype.includes`.
func sameValueZero(left, right any) bool {
	leftNumber, leftIsNumber := left.(float64)
	rightNumber, rightIsNumber := right.(float64)
	if leftIsNumber && rightIsNumber && math.IsNaN(leftNumber) && math.IsNaN(rightNumber) {
		return true
	}
	return strictEquals(left, right)
}

// jsString is `String(value)` for a scalar value.
func jsString(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return jskit.NumberToString(typed)
	case string:
		return typed
	case MergeKey:
		return "Symbol(<<)"
	}
	return ""
}

var errTimestamp = errors.New("!!timestamp expects a date, starting with yyyy-mm-dd")

// resolveTimestamp is `timestamp.resolve`.
func resolveTimestamp(text string, _ func(string), _ *Options) (*Scalar, error) {
	match := timestampPattern.FindStringSubmatch(text)
	if match == nil {
		return nil, errTimestamp
	}
	number := func(index int) float64 {
		value, ok := jskit.ToNumber(match[index])
		if !ok {
			return math.NaN()
		}
		return value
	}
	orZero := func(value float64) float64 {
		if value == 0 || math.IsNaN(value) {
			return 0
		}
		return value
	}
	year, month, day := number(1), number(2), number(3)
	hour, minute, second := orZero(number(4)), orZero(number(5)), orZero(number(6))
	millisecond := 0.0
	if match[7] != "" {
		millisecond, _ = jskit.ToNumber(jskit.Substring(match[7]+"00", 1, 4))
	}
	if year >= 0 && year <= 99 {
		year += 1900
	}
	date := dateUTC(year, month, day, hour, minute, second, millisecond)
	if zone := match[8]; zone != "" && zone != "Z" {
		offset := parseSexagesimal(zone)
		if math.Abs(offset) < 30 {
			offset *= 60
		}
		date -= 60000 * offset
	}
	return NewScalar(Timestamp(date)), nil
}

// dateUTC is Date.UTC(year, month - 1, day, hour, minute, second, millisecond) for the integral inputs the regexp allows.
func dateUTC(year, month, day, hour, minute, second, millisecond float64) float64 {
	moment := time.Date(int(year), time.Month(int(month)), int(day), int(hour), int(minute), int(math.Trunc(second)), 0, time.UTC)
	return float64(moment.UnixMilli()) + math.Trunc(millisecond)
}

// parseSexagesimal is `parseSexagesimal(str, false)` of timestamp.js.
func parseSexagesimal(text string) float64 {
	sign := text[0]
	parts := text
	if sign == '-' || sign == '+' {
		parts = text[1:]
	}
	result := 0.0
	for part := range strings.SplitSeq(strings.ReplaceAll(parts, "_", ""), ":") {
		value, _ := jskit.ToNumber(part)
		result = result*60 + value
	}
	if sign == '-' {
		return -result
	}
	return result
}

// decodeBase64Leniently is Buffer.from(text, 'base64'): it skips characters outside both alphabets and stops at '='.
func decodeBase64Leniently(text string) []byte {
	result := []byte{}
	accumulator, bits := 0, 0
	for index := 0; index < len(text); index++ {
		character := text[index]
		if character == '=' {
			break
		}
		var value int
		switch {
		case character >= 'A' && character <= 'Z':
			value = int(character - 'A')
		case character >= 'a' && character <= 'z':
			value = int(character-'a') + 26
		case character >= '0' && character <= '9':
			value = int(character-'0') + 52
		case character == '+' || character == '-':
			value = 62
		case character == '/' || character == '_':
			value = 63
		default:
			continue
		}
		accumulator = accumulator<<6 | value
		bits += 6
		if bits >= 8 {
			bits -= 8
			result = append(result, byte(accumulator>>bits&0xff))
		}
	}
	return result
}

func timeFromMilliseconds(milliseconds int64) time.Time {
	return time.UnixMilli(milliseconds).UTC()
}

var timestampPattern = regexp.MustCompile(`^([0-9]{4})-([0-9]{1,2})-([0-9]{1,2})` + // YYYY-Mm-Dd
	`(?:` + // time is optional
	`(?:t|T|[ \t]+)` + // t | T | whitespace
	`([0-9]{1,2}):([0-9]{1,2}):([0-9]{1,2}(\.[0-9]+)?)` + // Hh:Mm:Ss(.ss)?
	`(?:[ \t]*(Z|[-+][012]?[0-9](?::[0-9]{2})?))?` + // Z | +5 | -03:30
	`)?$`)

// The yaml-1.1 schema (`%YAML 1.1` documents).
var (
	yaml11TrueTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:bool",
		Test:          regexp.MustCompile(`^(?:Y|y|[Yy]es|YES|[Tt]rue|TRUE|[Oo]n|ON)$`),
		resolveScalar: scalarOf(true),
	}
	yaml11FalseTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:bool",
		Test:          regexp.MustCompile(`^(?:N|n|[Nn]o|NO|[Ff]alse|FALSE|[Oo]ff|OFF)$`),
		resolveScalar: scalarOf(false),
	}
	yaml11IntBinTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:int", Format: "BIN",
		Test:          regexp.MustCompile(`^[-+]?0b[0-1_]+$`),
		resolveScalar: yaml11IntResolver(2, 2),
	}
	yaml11IntOctTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:int", Format: "OCT",
		Test:          regexp.MustCompile(`^[-+]?0[0-7_]+$`),
		resolveScalar: yaml11IntResolver(1, 8),
	}
	yaml11IntTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:int",
		Test:          regexp.MustCompile(`^[-+]?[0-9][0-9_]*$`),
		resolveScalar: yaml11IntResolver(0, 10),
	}
	yaml11IntHexTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:int", Format: "HEX",
		Test:          regexp.MustCompile(`^[-+]?0x[0-9a-fA-F_]+$`),
		resolveScalar: yaml11IntResolver(2, 16),
	}
	yaml11FloatNaNTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:float",
		Test:          floatNaNTag.Test,
		resolveScalar: floatNaNTag.resolveScalar,
	}
	yaml11FloatExpTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:float", Format: "EXP",
		Test: regexp.MustCompile(`^[-+]?(?:[0-9][0-9_]*)?(?:\.[0-9_]*)?[eE][-+]?[0-9]+$`),
		resolveScalar: func(text string, _ func(string), _ *Options) (*Scalar, error) {
			number, _ := jskit.ParseFloat(strings.ReplaceAll(text, "_", ""))
			return NewScalar(number), nil
		},
	}
	yaml11FloatTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:float",
		Test: regexp.MustCompile(`^[-+]?(?:[0-9][0-9_]*)?\.[0-9_]*$`),
		resolveScalar: func(text string, _ func(string), _ *Options) (*Scalar, error) {
			number, _ := jskit.ParseFloat(strings.ReplaceAll(text, "_", ""))
			node := NewScalar(number)
			if dot := strings.IndexByte(text, '.'); dot != -1 {
				fraction := strings.ReplaceAll(text[dot+1:], "_", "")
				if fraction != "" && fraction[len(fraction)-1] == '0' {
					node.MinFractionDigits = len(fraction)
				}
			}
			return node, nil
		},
	}
	yaml11IntTimeTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:int", Format: "TIME",
		Test: regexp.MustCompile(`^[-+]?[0-9][0-9_]*(?::[0-5]?[0-9])+$`),
		resolveScalar: func(text string, _ func(string), _ *Options) (*Scalar, error) {
			return NewScalar(parseSexagesimal(text)), nil
		},
	}
	yaml11FloatTimeTag = &Tag{
		Default: defaultAlways, Tag: "tag:yaml.org,2002:float", Format: "TIME",
		Test: regexp.MustCompile(`^[-+]?[0-9][0-9_]*(?::[0-5]?[0-9])+\.[0-9_]*$`),
		resolveScalar: func(text string, _ func(string), _ *Options) (*Scalar, error) {
			return NewScalar(parseSexagesimal(text)), nil
		},
	}
	yaml11Tags = []*Tag{
		mapTag, seqTag, stringTag, nullTag, yaml11TrueTag, yaml11FalseTag, yaml11IntBinTag, yaml11IntOctTag, yaml11IntTag,
		yaml11IntHexTag, yaml11FloatNaNTag, yaml11FloatExpTag, yaml11FloatTag, binaryTag, mergeTag, omapTag, pairsTag,
		setTag, yaml11IntTimeTag, yaml11FloatTimeTag, timestampTag,
	}
)

// newYaml11Schema is `new Schema({ resolveKnownTags: false, schema: 'yaml-1.1', merge })`.
func newYaml11Schema() *Schema {
	return &Schema{Name: "yaml-1.1", Tags: append([]*Tag(nil), yaml11Tags...), KnownTags: map[string]*Tag{}, stringTag: stringTag}
}

// yaml11IntResolver is `intResolve(str, offset, radix, opt)` of yaml-1.1/int.js.
func yaml11IntResolver(offset, radix int) func(string, func(string), *Options) (*Scalar, error) {
	return func(text string, _ func(string), _ *Options) (*Scalar, error) {
		sign := text[0]
		start := offset
		if sign == '-' || sign == '+' {
			start++
		}
		digits := strings.ReplaceAll(text[start:], "_", "")
		number, _ := jskit.ParseInt(digits, radix)
		if sign == '-' {
			number = -1 * number
		}
		return NewScalar(number), nil
	}
}
