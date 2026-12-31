package contracts

import (
	"errors"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// httpMethods are the operations of a Path Item; OpenAPI 3.2 adds `query`.
var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace", "query"}

// additionalOperations holds the operations of other methods, such as COPY, since OpenAPI 3.2.
const additionalOperations = "additionalOperations"

var pathMembers = append(append([]string{}, httpMethods...), "parameters", additionalOperations)

// The schemas a boolean schema or an unsupported reference resolves to; they are told apart by identity.
var (
	unrestrictedSchema = newRecord()
	forbiddenSchema    = newRecord()
	unknownSchema      = newRecord()
)

var referenceMetadata = map[string]bool{
	"$ref": true, "$schema": true, "$id": true, "$comment": true, "$anchor": true, "$dynamicAnchor": true, "$defs": true,
	"title": true, "summary": true, "description": true, "default": true, "deprecated": true, "example": true, "examples": true,
}

var yamlDocumentName = jsre.MustCompile(`\.ya?ml$`, "i")

type openAPISource struct {
	value   any
	text    string
	locator func(segments []string) position
}

func (s *openAPISource) locate(segments []string) position {
	if s.locator == nil {
		s.locator = newJSONLocator(s.text)
	}
	return s.locator(segments)
}

// referenceOptions is OpenApiReferenceOptions; readDocument returns ok false for null. A nil reportFindings is an
// absent callback; findings are withheld only when it returns false.
type referenceOptions struct {
	entryFile string
	// newEntryFile is the name of the new document after a rename; "" means the same name.
	newEntryFile   string
	readDocument   func(side string, file string) (string, bool)
	reportFindings func() any
	// onUnresolved is told of a reference that cannot be followed; unknownCoverage marks one whose target could be
	// any file, so an unchanged entry may still depend on a changed one.
	onUnresolved func(side, fromFile, reference, reason string, unknownCoverage bool)
}

func (d *openAPISources) unresolved(fromFile, reference, reason string, unknownCoverage bool) {
	if d.options != nil && d.options.onUnresolved != nil {
		d.options.onUnresolved(d.side, fromFile, reference, reason, unknownCoverage)
	}
}

type openAPISources struct {
	side      string
	entryFile string
	entry     *openAPISource
	// jsonSchema31 says schemas are JSON Schema 2020-12, as since OpenAPI 3.1.
	jsonSchema31 bool
	// otherMethods says Path Items may hold additionalOperations.
	otherMethods bool
	options      *referenceOptions
	sources      map[string]*openAPISource
	read         func(file string) *openAPISource
}

func newRecord() record {
	return jskit.NewMap[string, any]()
}

func isOpenAPINode(value any) bool {
	_, ok := asRecord(value)
	return ok
}

func isPathMap(value any, allowExtensions bool) bool {
	object, ok := asRecord(value)
	if !ok {
		return false
	}
	for _, item := range entriesOf(object) {
		if !(allowExtensions && strings.HasPrefix(item.key, "x-")) && !isOpenAPINode(item.value) {
			return false
		}
	}
	return true
}

func isOpenAPIDocument(value any) bool {
	object, ok := asRecord(value)
	if !ok {
		return false
	}
	version, hasVersion := object.Get("openapi")
	paths, hasPaths := object.Get("paths")
	webhooks, hasWebhooks := object.Get("webhooks")
	_, versionIsText := version.(string)
	return (!hasVersion || versionIsText) && (!hasPaths || isPathMap(paths, true)) && (!hasWebhooks || isPathMap(webhooks, false))
}

func parseSource(text string, file string) (*openAPISource, error) {
	if yamlDocumentName.Test(file) {
		return parseYAML(text)
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	value, err := parseDocument(text)
	if err != nil {
		return nil, err
	}
	return &openAPISource{value: value, text: text}, nil
}

func createSources(text string, side string, options *referenceOptions) (*openAPISources, error) {
	entryFile := ""
	if options != nil {
		entryFile = options.entryFile
		if side == "new" && options.newEntryFile != "" {
			entryFile = options.newEntryFile
		}
	}
	entry, err := parseSource(text, entryFile)
	if err != nil {
		return nil, err
	}
	if !isOpenAPIDocument(entry.value) {
		return nil, errors.New("expected an OpenAPI document with object-valued paths, webhooks, and Path Items")
	}
	version, _ := memberOf(entry.value, "openapi").(string)
	document := &openAPISources{
		side:         side,
		entryFile:    entryFile,
		entry:        entry,
		jsonSchema31: strings.HasPrefix(version, "3.1.") || strings.HasPrefix(version, "3.2."),
		otherMethods: strings.HasPrefix(version, "3.2."),
		options:      options,
		sources:      map[string]*openAPISource{entryFile: entry},
	}
	document.read = document.readFile
	return document, nil
}

func (d *openAPISources) readFile(file string) *openAPISource {
	if source, seen := d.sources[file]; seen {
		return source
	}
	var source *openAPISource
	if d.options != nil && d.options.readDocument != nil {
		if text, ok := d.options.readDocument(d.side, file); ok {
			source, _ = parseSource(text, file)
		}
	}
	d.sources[file] = source
	return source
}

func (d *openAPISources) value(file string) any {
	if source := d.read(file); source != nil {
		return source.value
	}
	return nil
}

type candidate struct {
	ruleID, side string
	segments     []string
	message      string
}

type openAPIReporter struct {
	sources    map[string]*openAPISources
	options    *referenceOptions
	candidates []candidate
}

func (r *openAPIReporter) report(ruleID string, side string, segments []string, message string) {
	r.candidates = append(r.candidates, candidate{ruleID: ruleID, side: side, segments: segments, message: message})
}

func (r *openAPIReporter) locateFindings() []*rule.Finding {
	findings := []*rule.Finding{}
	if r.options != nil && r.options.reportFindings != nil {
		if answer, ok := r.options.reportFindings().(bool); ok && !answer {
			return findings
		}
	}
	for _, found := range r.candidates {
		file, segments := found.segments[0], found.segments[1:]
		source := r.sources[found.side].read(file)
		if source == nil {
			continue
		}
		at := source.locate(segments)
		finding := rule.EmptyFinding().
			Set("ruleId", found.ruleID).
			Set("side", found.side).
			Set("line", at.line).
			Set("column", at.column).
			Set("message", found.message)
		if r.options != nil {
			finding.Set("file", file)
		}
		findings = append(findings, finding)
	}
	return findings
}

// decodeURIComponent fails where JavaScript throws a URIError.
func decodeURIComponent(text string) (string, bool) {
	decoded, err := url.PathUnescape(text)
	if err != nil || !utf8.ValidString(decoded) {
		return "", false
	}
	return decoded, true
}

func localReferencePath(fromFile string, resource string) (string, bool, bool) {
	rawParts := strings.Split(resource, "/")
	parts := make([]string, len(rawParts))
	for index, part := range rawParts {
		decoded, ok := decodeURIComponent(part)
		if !ok {
			return "", false, false
		}
		parts[index] = decoded
	}
	if strings.HasPrefix(resource, "/") {
		return "", false, true
	}
	for _, part := range parts {
		if strings.ContainsAny(part, "/:\\?\x00") {
			return "", false, true
		}
	}
	file := path.Join(append([]string{path.Dir(fromFile)}, parts...)...)
	if file == ".." || strings.HasPrefix(file, "../") {
		return "", false, true
	}
	return file, true, true
}

type referenceTarget struct {
	value    any
	segments []string
}

func resolveReference(document *openAPISources, fromFile string, reference string) *referenceTarget {
	resource, fragment := reference, ""
	if start := strings.IndexByte(reference, '#'); start >= 0 {
		resource, fragment = reference[:start], reference[start+1:]
	}
	file := fromFile
	if resource != "" {
		local, found, ok := localReferencePath(fromFile, resource)
		if !ok || !found {
			return nil
		}
		file = local
	}
	pointer, ok := decodeURIComponent(fragment)
	if !ok || (pointer != "" && !strings.HasPrefix(pointer, "/")) {
		return nil
	}
	var segments []string
	if pointer != "" {
		for _, part := range strings.Split(pointer[1:], "/") {
			segments = append(segments, strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~"))
		}
	}
	value := document.value(file)
	for _, segment := range segments {
		member, own := ownMember(value, segment)
		if !own {
			member = nil
		}
		value = member
	}
	return &referenceTarget{value: value, segments: append([]string{file}, segments...)}
}

func hasIDBase(document *openAPISources, segments []string) bool {
	value := document.value(segments[0])
	declaresID := func(value any) bool {
		id, own := ownMember(value, "$id")
		_, isText := id.(string)
		return own && isText
	}
	for _, segment := range segments[1:] {
		if !isRecord(value) || !hasOwn(value, segment) {
			return false
		}
		if declaresID(value) {
			return true
		}
		value, _ = ownMember(value, segment)
	}
	return isRecord(value) && declaresID(value)
}

type resolvedNode struct {
	schema   record
	segments []string
}

type schemaSiblings struct {
	schema    record
	segments  []string
	reference string
}

func intersectSchemaReference(document *openAPISources, resolved resolvedNode, siblings []schemaSiblings) resolvedNode {
	if len(siblings) == 0 || resolved.schema == forbiddenSchema {
		return resolved
	}
	first := siblings[0]
	if len(siblings) == 1 && resolved.schema == unrestrictedSchema {
		return resolvedNode{schema: first.schema, segments: first.segments}
	}
	document.unresolved(first.segments[0], first.reference, "schema reference sibling constraints are unsupported", false)
	return resolvedNode{schema: unknownSchema, segments: first.segments}
}

func resolveDocumentNode(document *openAPISources, value any, segments []string, allowBoolean bool, visit func(node record, segments []string)) resolvedNode {
	if flag, isBool := value.(bool); isBool && allowBoolean {
		if flag {
			return resolvedNode{schema: unrestrictedSchema, segments: segments}
		}
		return resolvedNode{schema: forbiddenSchema, segments: segments}
	}
	schema, _ := asRecord(value)
	seen := map[record]bool{}
	var siblings []schemaSiblings
	for schema != nil {
		reference, isText := memberOf(schema, "$ref").(string)
		if !isText {
			break
		}
		if allowBoolean && hasIDBase(document, segments) {
			document.unresolved(segments[0], reference, "schema base URI declared by $id is unsupported", true)
			return resolvedNode{schema: unknownSchema, segments: segments}
		}
		target := resolveReference(document, segments[0], reference)
		var booleanTarget, isBoolean bool
		if target != nil {
			booleanTarget, isBoolean = target.value.(bool)
		}
		booleanSchema := isBoolean && allowBoolean
		if target == nil || (!booleanSchema && !isOpenAPINode(target.value)) || seen[schema] {
			document.unresolved(segments[0], reference, "", false)
			return resolvedNode{segments: segments}
		}
		if allowBoolean {
			sibling := newRecord()
			constrained := false
			schema.Each(func(key string, item any) {
				if key == "$ref" {
					return
				}
				sibling.Set(key, item)
				if !strings.HasPrefix(key, "x-") && !referenceMetadata[key] {
					constrained = true
				}
			})
			if constrained {
				siblings = append(siblings, schemaSiblings{schema: sibling, segments: segments, reference: reference})
			}
		}
		if visit != nil {
			visit(schema, segments)
		}
		seen[schema] = true
		if booleanSchema {
			resolved := resolvedNode{schema: forbiddenSchema, segments: target.segments}
			if booleanTarget {
				resolved.schema = unrestrictedSchema
			}
			return intersectSchemaReference(document, resolved, siblings)
		}
		schema, _ = asRecord(target.value)
		segments = target.segments
	}
	if schema != nil && visit != nil {
		visit(schema, segments)
	}
	return intersectSchemaReference(document, resolvedNode{schema: schema, segments: segments}, siblings)
}

func resolveSchema(document *openAPISources, schema any, segments []string) resolvedNode {
	return resolveDocumentNode(document, schema, segments, document.jsonSchema31, nil)
}

func resolveNode(document *openAPISources, node any, segments []string) resolvedNode {
	return resolveDocumentNode(document, node, segments, false, nil)
}

// pathItem is a Path Item with its members gathered along a $ref chain, each from the first node that has it.
type pathItem struct {
	item     record
	location map[string][]string
	segments []string
}

func (p *pathItem) segmentsFor(member string) []string {
	if location, ok := p.location[member]; ok {
		return location
	}
	return p.segments
}

func (p *pathItem) member(name string) any {
	value, _ := p.item.Get(name)
	return value
}

// pathOperation is one operation of a Path Item; method is the HTTP method as sent.
type pathOperation struct {
	method   string
	value    any
	segments []string
}

func (p *pathItem) operations(document *openAPISources) []pathOperation {
	if p == nil {
		return nil
	}
	var operations []pathOperation
	for _, field := range httpMethods {
		if value := p.member(field); truthy(value) {
			operations = append(operations, pathOperation{strings.ToUpper(field), value, appendSegments(p.segmentsFor(field), field)})
		}
	}
	if !document.otherMethods {
		return operations
	}
	segments := appendSegments(p.segmentsFor(additionalOperations), additionalOperations)
	for _, entry := range entriesOf(p.member(additionalOperations)) {
		if isOpenAPINode(entry.value) {
			operations = append(operations, pathOperation{entry.key, entry.value, appendSegments(segments, entry.key)})
		}
	}
	return operations
}

func resolvePathItem(document *openAPISources, raw any, segments []string) *pathItem {
	result := &pathItem{item: newRecord(), location: map[string][]string{}, segments: segments}
	resolved := resolveDocumentNode(document, raw, segments, false, func(source record, memberSegments []string) {
		for _, member := range pathMembers {
			value, own := source.Get(member)
			if _, located := result.location[member]; !own || located {
				continue
			}
			result.location[member] = memberSegments
			result.item.Set(member, value)
		}
	})
	if resolved.schema == nil {
		return nil
	}
	return result
}
