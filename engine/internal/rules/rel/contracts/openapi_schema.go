// Schema types, flattening and compatibility.
package contracts

import (
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

const (
	maxSchemaDepth      = 8
	maxFlattenedFields  = 50_000
	typeAny             = "any"
	typeUnrestricted    = "unrestricted"
	typeNever           = "never"
	schemaTypeName      = 0
	schemaTypeUnion     = 1
	schemaTypeArrayOf   = 2
	flattenedFieldLimit = "schema expands to more than 50000 fields through shared references, too large to compare."
)

var jsonSchemaTypes = map[string]bool{"array": true, "boolean": true, "integer": true, "null": true, "number": true, "object": true, "string": true}

var opaqueSchemaKeywords = []string{"allOf", "anyOf", "oneOf", "not", "if", "const", "enum", "$dynamicRef"}

// schemaType is SchemaType: a type name, a union of types, or an array of a type. Unions and arrays compare by
// identity, as the TypeScript objects do.
type schemaType struct {
	kind  int
	name  string
	union []*schemaType
	items *schemaType
}

func namedType(name string) *schemaType {
	return &schemaType{kind: schemaTypeName, name: name}
}

func (t *schemaType) is(name string) bool {
	return t.kind == schemaTypeName && t.name == name
}

type schemaSource struct {
	document  *openAPISources
	rawSchema any
	segments  []string
}

// flatField is one field of a flattened object schema, keyed by its structured path.
type flatField struct {
	label      string
	parentKey  string
	hasParent  bool
	fieldType  *schemaType
	required   bool
	enumValues any
	itemEnum   itemEnum
	segments   []string
	branches   []string
}

// itemEnum is the values an array's items may have, nil without a list.
type itemEnum struct {
	values   any
	segments []string
}

func arrayItemEnum(document *openAPISources, array resolvedNode) itemEnum {
	if kinds, _ := declaredTypes(array.schema); !slices.Contains(kinds, "array") {
		return itemEnum{}
	}
	items := resolveSchema(document, memberOf(array.schema, "items"), appendSegments(array.segments, "items"))
	return itemEnum{values: memberOf(items.schema, "enum"), segments: appendSegments(items.segments, "enum")}
}

type flattenedFields struct {
	root             resolvedNode
	fields           *jskit.Map[string, *flatField]
	hiddenBy         string
	excludedBranches map[string]bool
	itemObjects      map[string]bool
	visitedFields    int
}

func jsonValueKind(value any) string {
	switch typed := value.(type) {
	case jsonNull:
		return "null"
	case []any:
		return "array"
	case float64:
		if !math.IsInf(typed, 0) && typed == math.Trunc(typed) {
			return "integer"
		}
		return "number"
	case string:
		return "string"
	case bool:
		return "boolean"
	case nil:
		return "undefined"
	}
	return "object"
}

func sortKinds(kinds []string) []string {
	jskit.SortStable(kinds, jskit.CompareStrings)
	return kinds
}

func explicitSchemaKinds(document *openAPISources, schema record) ([]string, bool) {
	declared, has := schema.Get("type")
	if !has {
		return nil, false
	}
	list, isList := declared.([]any)
	if !isList {
		list = []any{declared}
	}
	var kinds []string
	known := true
	for _, item := range list {
		kind, isText := item.(string)
		if !isText {
			kind, known = jsString(item), false
		}
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	version, _ := memberOf(document.entry.value, "openapi").(string)
	if _, isText := declared.(string); isText && truthy(memberOf(schema, "nullable")) && strings.HasPrefix(version, "3.0.") && !slices.Contains(kinds, "null") {
		kinds = append(kinds, "null")
	}
	if len(kinds) == 0 {
		return []string{typeAny}, true
	}
	if isList {
		for _, kind := range kinds {
			if !known || !jsonSchemaTypes[kind] {
				return []string{typeAny}, true
			}
		}
	}
	values, isEnum := memberOf(schema, "enum").([]any)
	if !isEnum {
		return sortKinds(kinds), true
	}
	var matching []string
	for _, value := range values {
		kind := jsonValueKind(value)
		if (slices.Contains(kinds, kind) || (kind == "integer" && slices.Contains(kinds, "number"))) && !slices.Contains(matching, kind) {
			matching = append(matching, kind)
		}
	}
	return sortKinds(matching), true
}

func resolveSchemaType(document *openAPISources, rawSchema any, segments []string, seen map[record]bool) *schemaType {
	resolved := resolveSchema(document, rawSchema, segments)
	schema := resolved.schema
	switch {
	case schema == nil || schema == unknownSchema || seen[schema]:
		return namedType(typeAny)
	case schema == unrestrictedSchema:
		return namedType(typeUnrestricted)
	case schema == forbiddenSchema:
		return namedType(typeNever)
	}
	checkNesting(len(seen))
	seen[schema] = true
	defer delete(seen, schema)
	arrayType := func() *schemaType {
		if hasOwn(schema, "prefixItems") {
			return &schemaType{kind: schemaTypeArrayOf, items: namedType(typeAny)}
		}
		items, hasItems := schema.Get("items")
		if !hasItems && document.jsonSchema31 {
			return &schemaType{kind: schemaTypeArrayOf, items: namedType(typeUnrestricted)}
		}
		return &schemaType{kind: schemaTypeArrayOf, items: resolveSchemaType(document, items, appendSegments(resolved.segments, "items"), seen)}
	}
	if kinds, ok := explicitSchemaKinds(document, schema); ok {
		if len(kinds) == 0 {
			return namedType(typeNever)
		}
		types := make([]*schemaType, len(kinds))
		for index, kind := range kinds {
			if kind == "array" {
				types[index] = arrayType()
			} else {
				types[index] = namedType(kind)
			}
		}
		if len(types) == 1 {
			return types[0]
		}
		return &schemaType{kind: schemaTypeUnion, union: types}
	}
	if document.jsonSchema31 {
		for _, keyword := range opaqueSchemaKeywords {
			if hasOwn(schema, keyword) {
				return namedType(typeAny)
			}
		}
		return namedType(typeUnrestricted)
	}
	if truthy(memberOf(schema, "properties")) {
		return namedType("object")
	}
	return namedType(typeAny)
}

func appendSegments(segments []string, more ...string) []string {
	return append(append(make([]string, 0, len(segments)+len(more)), segments...), more...)
}

type schemaPart struct {
	schema   record
	segments []string
}

func compositeParts(document *openAPISources, schema record, segments []string, seen map[record]bool) []schemaPart {
	var parts []schemaPart
	var collect func(rawSchema any, rawSegments []string, depth int)
	collect = func(rawSchema any, rawSegments []string, depth int) {
		checkNesting(depth)
		resolved := resolveSchema(document, rawSchema, rawSegments)
		if resolved.schema == nil || seen[resolved.schema] {
			return
		}
		seen[resolved.schema] = true
		parts = append(parts, schemaPart{schema: resolved.schema, segments: resolved.segments})
		for index, member := range listOf(memberOf(resolved.schema, "allOf")) {
			collect(member, appendSegments(resolved.segments, "allOf", strconv.Itoa(index)), depth+1)
		}
	}
	collect(schema, segments, 0)
	return parts
}

// fieldPath segments: nil is traversal into array items, a string a literal property name.
type fieldPath []*string

func (p fieldPath) key() string {
	items := make([]any, len(p))
	for index, segment := range p {
		if segment != nil {
			items[index] = *segment
		}
	}
	return jskit.JSONStringify(items)
}

func (p fieldPath) label() string {
	label := ""
	for _, segment := range p {
		switch {
		case segment == nil:
			label += "[]"
		case *segment == "" || strings.ContainsAny(*segment, ".[]"):
			label += "[" + jskit.JSONStringify(*segment) + "]"
		case label != "":
			label += "." + *segment
		default:
			label += *segment
		}
	}
	return label
}

func (p fieldPath) with(segment *string) fieldPath {
	return append(append(make(fieldPath, 0, len(p)+1), p...), segment)
}

func declaredTypes(schema record) ([]string, bool) {
	if schema == forbiddenSchema || schema == unknownSchema {
		return []string{}, true
	}
	switch declared := memberOf(schema, "type").(type) {
	case string:
		return []string{declared}, true
	case []any:
		kinds := make([]string, 0, len(declared))
		for _, item := range declared {
			if kind, ok := item.(string); ok {
				kinds = append(kinds, kind)
			}
		}
		return kinds, true
	}
	return nil, false
}

// combinedType: a metadata-only allOf member does not relax constraints imposed by its siblings.
func combinedType(previous *schemaType, next *schemaType) *schemaType {
	switch {
	case next.is(typeAny) || next.is(typeUnrestricted):
		return previous
	case acceptsAll(previous, next):
		return next
	case acceptsAll(next, previous):
		return previous
	}
	return namedType(typeAny)
}

func combinedEnums(previous any, next any) any {
	if !truthy(previous) || !truthy(next) {
		if nullish(previous) {
			return next
		}
		return previous
	}
	allowed := map[string]bool{}
	for _, value := range listOf(next) {
		allowed[enumValueKey(value)] = true
	}
	kept := []any{}
	for _, value := range listOf(previous) {
		if allowed[enumValueKey(value)] {
			kept = append(kept, value)
		}
	}
	return kept
}

type flattenState struct {
	prefix   fieldPath
	depth    int
	seen     map[record]bool
	branches []string
}

// flattenSchema flattens object and array fields without conflating an item's path with a literal property name;
// oneOf and anyOf are not walked. Only properties visible in the given direction are part of the contract.
func flattenSchema(source schemaSource, hiddenBy string) (*flattenedFields, error) {
	flattened := &flattenedFields{
		fields: jskit.NewMap[string, *flatField](), hiddenBy: hiddenBy,
		excludedBranches: map[string]bool{}, itemObjects: map[string]bool{},
	}
	err := flattenInto(flattened, source, flattenState{seen: map[record]bool{}})
	return flattened, err
}

func copySet(set map[record]bool) map[record]bool {
	copied := make(map[record]bool, len(set)+1)
	for key := range set {
		copied[key] = true
	}
	return copied
}

// mergeEarlierField adds what another composite part already declared about the same field.
func mergeEarlierField(field, previous *flatField) {
	field.fieldType = combinedType(previous.fieldType, field.fieldType)
	field.required = field.required || previous.required
	field.enumValues = combinedEnums(previous.enumValues, field.enumValues)
	field.itemEnum.values = combinedEnums(previous.itemEnum.values, field.itemEnum.values)
	if field.itemEnum.segments == nil {
		field.itemEnum.segments = previous.itemEnum.segments
	}
}

func flattenInto(flattened *flattenedFields, source schemaSource, state flattenState) error {
	if state.depth > maxSchemaDepth {
		return nil
	}
	document := source.document
	resolved := resolveSchema(document, source.rawSchema, source.segments)
	if state.depth == 0 {
		flattened.root = resolved
	}
	schema := resolved.schema
	if schema == nil || state.seen[schema] {
		return nil
	}
	typeSet, typed := declaredTypes(schema)
	prefixKey := state.prefix.key()
	arrayBranch := "array:" + prefixKey
	objectBranch := "object:" + prefixKey
	if typed && !slices.Contains(typeSet, "array") {
		flattened.excludedBranches[arrayBranch] = true
	}
	if typed && !slices.Contains(typeSet, "object") {
		flattened.excludedBranches[objectBranch] = true
	}
	if typed && slices.Contains(typeSet, "array") {
		arrayAncestors := copySet(state.seen)
		arrayAncestors[schema] = true
		items := memberOf(schema, "items")
		err := flattenInto(flattened, schemaSource{document: document, rawSchema: items, segments: appendSegments(resolved.segments, "items")}, flattenState{
			prefix:   state.prefix.with(nil),
			depth:    state.depth + 1,
			seen:     arrayAncestors,
			branches: append(append([]string{}, state.branches...), arrayBranch),
		})
		if err != nil {
			return err
		}
	}
	if typed && !slices.Contains(typeSet, "object") {
		return nil
	}
	if len(state.prefix) > 0 && state.prefix[len(state.prefix)-1] == nil {
		flattened.itemObjects[prefixKey] = true
	}
	objectBranches := append(append([]string{}, state.branches...), objectBranch)
	visited := copySet(state.seen)
	parts := compositeParts(document, schema, resolved.segments, visited)
	required := map[string]bool{}
	hiddenNames := map[string]bool{}
	for _, part := range parts {
		for _, name := range listOf(memberOf(part.schema, "required")) {
			if text, ok := name.(string); ok {
				required[text] = true
			}
		}
	}
	for _, part := range parts {
		for _, property := range entriesOf(memberOf(part.schema, "properties")) {
			propertySchema := resolveSchema(document, property.value, appendSegments(part.segments, "properties", property.key)).schema
			if memberOf(propertySchema, flattened.hiddenBy) == true {
				hiddenNames[property.key] = true
			}
		}
	}
	for _, part := range parts {
		for _, property := range entriesOf(memberOf(part.schema, "properties")) {
			name := property.key
			if hiddenNames[name] {
				continue
			}
			propertySegments := appendSegments(part.segments, "properties", name)
			propertyResolved := resolveSchema(document, property.value, propertySegments)
			path := state.prefix.with(&name)
			flattened.visitedFields++
			if flattened.visitedFields > maxFlattenedFields {
				return errors.New(flattenedFieldLimit)
			}
			key := path.key()
			previous, hasPrevious := flattened.fields.Get(key)
			fieldType := resolveSchemaType(document, propertyResolved.schema, propertyResolved.segments, map[record]bool{})
			field := &flatField{
				label:      path.label(),
				parentKey:  prefixKey,
				hasParent:  len(state.prefix) > 0,
				fieldType:  fieldType,
				required:   required[name],
				enumValues: memberOf(propertyResolved.schema, "enum"),
				itemEnum:   arrayItemEnum(document, propertyResolved),
				segments:   propertySegments,
				branches:   objectBranches,
			}
			if propertyResolved.segments[0] != propertySegments[0] {
				field.segments = propertyResolved.segments
			}
			if hasPrevious {
				mergeEarlierField(field, previous)
			} else {
				field.enumValues = combinedEnums(nil, field.enumValues)
			}
			flattened.fields.Set(key, field)
			err := flattenInto(flattened, schemaSource{document: document, rawSchema: property.value, segments: propertySegments}, flattenState{
				prefix:   path,
				depth:    state.depth + 1,
				seen:     visited,
				branches: objectBranches,
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// acceptsAll: every integer is a number, so `number` accepts all `integer` values (also as array items).
func acceptsAll(wider *schemaType, narrower *schemaType) bool {
	if wider.is(typeUnrestricted) || narrower.is(typeNever) || wider.is(typeAny) || narrower.is(typeAny) {
		return true
	}
	if narrower.kind == schemaTypeUnion {
		for _, member := range narrower.union {
			if !acceptsAll(wider, member) {
				return false
			}
		}
		return true
	}
	if wider.kind == schemaTypeUnion {
		for _, member := range wider.union {
			if acceptsAll(member, narrower) {
				return true
			}
		}
		return false
	}
	if wider == narrower || (wider.kind == schemaTypeName && narrower.kind == schemaTypeName && wider.name == narrower.name) ||
		(wider.is("number") && narrower.is("integer")) {
		return true
	}
	return wider.kind == schemaTypeArrayOf && narrower.kind == schemaTypeArrayOf && acceptsAll(wider.items, narrower.items)
}

func displayType(t *schemaType) string {
	switch t.kind {
	case schemaTypeUnion:
		parts := make([]string, len(t.union))
		for index, member := range t.union {
			parts[index] = displayType(member)
		}
		return strings.Join(parts, " | ")
	case schemaTypeArrayOf:
		return "array<" + displayType(t.items) + ">"
	}
	return t.name
}

// requestTypeBreaks: widening a request type and narrowing a response type keep old clients working.
func requestTypeBreaks(oldType *schemaType, newType *schemaType) bool {
	return !oldType.is(typeAny) && !newType.is(typeAny) && !acceptsAll(newType, oldType)
}

func responseTypeBreaks(oldType *schemaType, newType *schemaType) bool {
	return requestTypeBreaks(newType, oldType)
}
