// Breaking changes between two versions of an OpenAPI 3 or Swagger 2 JSON document.
package contracts

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

type contentPart struct {
	schema   any
	segments []string
}

type contentChoice struct {
	mediaType  string
	schema     any
	segments   []string
	mediaTypes map[string]contentPart
}

type responsePart struct {
	status     string
	schema     any
	segments   []string
	mediaType  string
	mediaTypes map[string]contentPart
}

type bodyPart struct {
	schema           any
	segments         []string
	hasSegments      bool
	mediaType        string
	mediaTypes       map[string]contentPart
	required         bool
	requiredSegments []string
	// unknown: the body could not be resolved, so nothing is known about it.
	unknown bool
}

type parameterPart struct {
	label        string
	required     bool
	paramType    *schemaType
	enumValues   any
	itemEnum     itemEnum
	segments     []string
	typeSegments []string
	enumSegments []string
}

type operationPart struct {
	document   *openAPISources
	responses  []responsePart
	body       *bodyPart
	parameters *jskit.Map[string, parameterPart]
}

type comparison struct {
	reporter *openAPIReporter
	label    string
}

func (c comparison) report(ruleID string, side string, segments []string, message string) {
	c.reporter.report(ruleID, side, segments, message)
}

func collectContent(content any, baseSegments []string) *contentChoice {
	if !isRecord(content) {
		return nil
	}
	entries := entriesOf(content)
	mediaTypes := make(map[string]contentPart, len(entries))
	for _, item := range entries {
		mediaTypes[item.key] = contentPart{schema: memberOf(item.value, "schema"), segments: appendSegments(baseSegments, "content", item.key, "schema")}
	}
	mediaType := ""
	found := false
	for _, item := range entries {
		if strings.Contains(item.key, "json") {
			mediaType, found = item.key, true
			break
		}
	}
	if !found && len(entries) > 0 {
		mediaType = entries[0].key
	}
	if mediaType == "" {
		return nil
	}
	chosen := mediaTypes[mediaType]
	return &contentChoice{mediaType: mediaType, schema: chosen.schema, segments: chosen.segments, mediaTypes: mediaTypes}
}

func successResponses(document *openAPISources, operation any, operationSegments []string) []responsePart {
	var responses []responsePart
	for _, item := range entriesOf(memberOf(operation, "responses")) {
		if !strings.HasPrefix(item.key, "2") {
			continue
		}
		response := resolveNode(document, item.value, appendSegments(operationSegments, "responses", item.key))
		content := collectContent(memberOf(response.schema, "content"), response.segments)
		var schema any
		if content != nil {
			schema = content.schema
		}
		if nullish(schema) {
			schema = memberOf(response.schema, "schema")
		}
		part := responsePart{status: item.key, schema: schema, segments: appendSegments(response.segments, "schema")}
		if content != nil {
			part.segments, part.mediaType, part.mediaTypes = content.segments, content.mediaType, content.mediaTypes
		}
		if content != nil || schema != nil {
			responses = append(responses, part)
		}
	}
	return responses
}

func unknownBody() *bodyPart {
	return &bodyPart{unknown: true, segments: []string{}, hasSegments: true, requiredSegments: []string{}}
}

func requestBodySchema(document *openAPISources, item *pathItem, operation any, pathSegments []string, operationSegments []string) *bodyPart {
	if requestBody := memberOf(operation, "requestBody"); truthy(requestBody) {
		body := resolveNode(document, requestBody, appendSegments(operationSegments, "requestBody"))
		if body.schema == nil {
			return unknownBody()
		}
		part := &bodyPart{segments: []string{}, hasSegments: true, required: memberOf(body.schema, "required") == true, requiredSegments: appendSegments(body.segments, "required")}
		if content := collectContent(memberOf(body.schema, "content"), body.segments); content != nil {
			part.schema, part.segments, part.mediaType, part.mediaTypes = content.schema, content.segments, content.mediaType, content.mediaTypes
		}
		return part
	}
	// Swagger 2 operations can inherit the body parameter from their path item.
	owners := []struct {
		parameters any
		segments   []string
	}{{memberOf(operation, "parameters"), operationSegments}, {item.member("parameters"), pathSegments}}
	for _, owner := range owners {
		for index, parameter := range parameterList(owner.parameters, "entries") {
			body := resolveNode(document, parameter, appendSegments(owner.segments, "parameters", strconv.Itoa(index)))
			if body.schema == nil {
				return unknownBody()
			}
			if memberOf(body.schema, "in") == "body" {
				return &bodyPart{
					schema:           memberOf(body.schema, "schema"),
					segments:         appendSegments(body.segments, "schema"),
					hasSegments:      true,
					required:         memberOf(body.schema, "required") == true,
					requiredSegments: appendSegments(body.segments, "required"),
				}
			}
		}
	}
	return nil
}

type operationSource struct {
	document          *openAPISources
	item              *pathItem
	operation         any
	pathSegments      []string
	operationSegments []string
}

// parameterList is `owner.parameters ?? []`, failing as JavaScript does where the value is not a list.
func parameterList(value any, method string) []any {
	if list, ok := value.([]any); ok || nullish(value) {
		return list
	}
	suffix := " is not a function"
	if method == "entries" {
		suffix += " or its return value is not iterable"
	}
	panic(contractError{message: "(owner.parameters ?? [])." + method + suffix})
}

func parameterMap(source operationSource, pathPositions *jskit.Map[string, int]) *jskit.Map[string, parameterPart] {
	parameters := jskit.NewMap[string, parameterPart]()
	owners := []struct {
		parameters any
		segments   []string
	}{{source.item.member("parameters"), source.pathSegments}, {memberOf(source.operation, "parameters"), source.operationSegments}}
	for _, owner := range owners {
		for index, raw := range parameterList(owner.parameters, "forEach") {
			addParameter(parameters, source.document, raw, appendSegments(owner.segments, "parameters", strconv.Itoa(index)), pathPositions)
		}
	}
	return parameters
}

// addParameter records one declared parameter under the key that matches it between the two documents.
func addParameter(parameters *jskit.Map[string, parameterPart], document *openAPISources, raw any, segments []string, pathPositions *jskit.Map[string, int]) {
	resolved := resolveNode(document, raw, segments)
	parameter := resolved.schema
	location := memberOf(parameter, "in")
	if parameter == nil || location == "body" {
		return
	}
	schema := resolved
	if inner, has := parameter.Get("schema"); has {
		schema = resolveSchema(document, inner, appendSegments(resolved.segments, "schema"))
	}
	name := memberOf(parameter, "name")
	key := jsString(location) + ":" + jsString(name)
	if location == "header" {
		// HTTP field names are case-insensitive. Keep the original spelling in the report.
		key = strings.ToLower(key)
	}
	if text, isText := name.(string); isText && location == "path" {
		if position, ok := pathPositions.Get(text); ok {
			key = "path:" + strconv.Itoa(position)
		}
	}
	enumValues, hasEnum := schema.schema, false
	var values any
	if enumValues != nil {
		values, hasEnum = enumValues.Get("enum")
	}
	if nullish(values) {
		values = memberOf(parameter, "enum")
	}
	enumSegments := resolved.segments
	if hasEnum {
		enumSegments = schema.segments
	}
	parameters.Set(key, parameterPart{
		label:        jsString(location) + ` parameter "` + jsString(name) + `"`,
		required:     memberOf(parameter, "required") == true || location == "path",
		paramType:    resolveSchemaType(document, schema.schema, schema.segments, map[record]bool{}),
		enumValues:   values,
		itemEnum:     arrayItemEnum(document, schema),
		segments:     resolved.segments,
		typeSegments: appendSegments(schema.segments, "type"),
		enumSegments: appendSegments(enumSegments, "enum"),
	})
}

func removedValues(oldValues any, newValues any) []any {
	oldList, oldIsList := oldValues.([]any)
	newList, newIsList := newValues.([]any)
	if !oldIsList || !newIsList {
		return nil
	}
	allowed := map[string]bool{}
	for _, value := range newList {
		allowed[enumValueKey(value)] = true
	}
	var removed []any
	for _, value := range oldList {
		if !allowed[enumValueKey(value)] {
			removed = append(removed, value)
		}
	}
	return removed
}

func joinedValues(values []any) string {
	parts := make([]string, len(values))
	for index, value := range values {
		parts[index] = stringify(value)
	}
	return strings.Join(parts, ", ")
}

func compareBodyType(context comparison, bodyLabel string, typeBreaks func(oldType, newType *schemaType) bool, oldBody schemaSource, newBody schemaSource) {
	oldType := resolveSchemaType(oldBody.document, oldBody.rawSchema, oldBody.segments, map[record]bool{})
	newRoot := resolveSchema(newBody.document, newBody.rawSchema, newBody.segments)
	newType := resolveSchemaType(newBody.document, newRoot.schema, newRoot.segments, map[record]bool{})
	if typeBreaks(oldType, newType) {
		context.report("api-type-changed", "new", newRoot.segments,
			bodyLabel+" of "+context.label+" changed type from "+displayType(oldType)+" to "+displayType(newType)+".")
	}
}

func excluded(field *flatField, excludedBranches map[string]bool) bool {
	for _, branch := range field.branches {
		if excludedBranches[branch] {
			return true
		}
	}
	return false
}

func compareResponses(context comparison, oldPart operationPart, newPart operationPart) error {
	for _, oldResponse := range oldPart.responses {
		if oldResponse.schema == nil {
			continue
		}
		var newResponse *responsePart
		for index := range newPart.responses {
			if newPart.responses[index].status == oldResponse.status {
				newResponse = &newPart.responses[index]
				break
			}
		}
		if newResponse == nil {
			continue
		}
		matched, isMatched := contentPart{}, false
		if oldResponse.mediaType != "" && newResponse.mediaTypes != nil {
			matched, isMatched = newResponse.mediaTypes[oldResponse.mediaType]
		}
		newSchema, newSegments := newResponse.schema, newResponse.segments
		if isMatched {
			newSchema, newSegments = matched.schema, matched.segments
		}
		if newSchema == nil {
			continue
		}
		oldBody := schemaSource{document: oldPart.document, rawSchema: oldResponse.schema, segments: oldResponse.segments}
		newBody := schemaSource{document: newPart.document, rawSchema: newSchema, segments: newSegments}
		compareBodyType(context, "Response body ("+oldResponse.status+")", responseTypeBreaks, oldBody, newBody)
		oldFlat, err := flattenSchema(oldBody, "writeOnly")
		if err != nil {
			return err
		}
		newFlat, err := flattenSchema(newBody, "writeOnly")
		if err != nil {
			return err
		}
		for _, fieldKey := range oldFlat.fields.Keys() {
			oldField, _ := oldFlat.fields.Get(fieldKey)
			if excluded(oldField, newFlat.excludedBranches) {
				continue
			}
			newField, found := newFlat.fields.Get(fieldKey)
			switch {
			case !found:
				context.report("api-removed-field", "old", oldField.segments,
					`Response field "`+oldField.label+`" of `+context.label+" ("+oldResponse.status+") was removed. Clients that read it get undefined or fail to parse the response.")
			case responseTypeBreaks(oldField.fieldType, newField.fieldType):
				context.report("api-type-changed", "new", newField.segments,
					`Response field "`+newField.label+`" of `+context.label+" changed type from "+displayType(oldField.fieldType)+" to "+displayType(newField.fieldType)+
						". Clients that parse it as "+displayType(oldField.fieldType)+" break.")
			}
		}
	}
	return nil
}

func compareRequestBody(context comparison, oldPart operationPart, newPart operationPart) error {
	oldBody, newBody := oldPart.body, newPart.body
	if newBody != nil && newBody.required && !(oldBody != nil && oldBody.required) && !(oldBody != nil && oldBody.unknown) {
		context.report("api-required-input", "new", newBody.requiredSegments,
			"The request body of "+context.label+" is now required. Clients that omit it are rejected.")
	}
	if oldBody == nil || newBody == nil {
		return nil
	}
	newSchema, newSegments, hasNewSegments := newBody.schema, newBody.segments, newBody.hasSegments
	if oldBody.mediaType != "" && newBody.mediaTypes != nil {
		if matched, ok := newBody.mediaTypes[oldBody.mediaType]; ok {
			newSchema, newSegments, hasNewSegments = matched.schema, matched.segments, true
		}
	}
	if oldBody.schema == nil || newSchema == nil || !hasNewSegments {
		return nil
	}
	oldSource := schemaSource{document: oldPart.document, rawSchema: oldBody.schema, segments: oldBody.segments}
	newSource := schemaSource{document: newPart.document, rawSchema: newSchema, segments: newSegments}
	compareBodyType(context, "Request body", requestTypeBreaks, oldSource, newSource)
	oldFlat, err := flattenSchema(oldSource, "readOnly")
	if err != nil {
		return err
	}
	newFlat, err := flattenSchema(newSource, "readOnly")
	if err != nil {
		return err
	}
	if removed := removedValues(memberOf(oldFlat.root.schema, "enum"), memberOf(newFlat.root.schema, "enum")); len(removed) > 0 {
		context.report("api-enum-value-removed", "new", newFlat.root.segments,
			"Request body of "+context.label+" no longer accepts "+joinedValues(removed)+". Clients that send it are rejected.")
	}
	newItems := arrayItemEnum(newPart.document, newFlat.root)
	if removed := removedValues(arrayItemEnum(oldPart.document, oldFlat.root).values, newItems.values); len(removed) > 0 {
		context.report("api-enum-value-removed", "new", newItems.segments,
			"Request body of "+context.label+" no longer accepts "+joinedValues(removed)+" in its list. Clients that send it are rejected.")
	}
	for _, fieldKey := range newFlat.fields.Keys() {
		newField, _ := newFlat.fields.Get(fieldKey)
		if excluded(newField, oldFlat.excludedBranches) {
			continue
		}
		oldField, hasOld := oldFlat.fields.Get(fieldKey)
		var oldParent *flatField
		if newField.hasParent {
			oldParent, _ = oldFlat.fields.Get(newField.parentKey)
		}
		if !hasOld && newField.hasParent && oldParent == nil && !oldFlat.itemObjects[newField.parentKey] {
			continue
		}
		if newField.required && !(hasOld && oldField.required) {
			context.report("api-required-input", "new", newField.segments,
				`Request field "`+newField.label+`" of `+context.label+" is now required. Clients that do not send it get a 400 response.")
		}
		if hasOld && requestTypeBreaks(oldField.fieldType, newField.fieldType) {
			context.report("api-type-changed", "new", newField.segments,
				`Request field "`+newField.label+`" of `+context.label+" changed type from "+displayType(oldField.fieldType)+" to "+displayType(newField.fieldType)+
					". Clients that send "+displayType(oldField.fieldType)+" are rejected.")
		}
		var oldValues any
		if hasOld {
			oldValues = oldField.enumValues
		}
		if removed := removedValues(oldValues, newField.enumValues); len(removed) > 0 {
			context.report("api-enum-value-removed", "new", newField.segments,
				`Request field "`+newField.label+`" of `+context.label+" no longer accepts "+joinedValues(removed)+". Clients that send it are rejected.")
		}
		if !hasOld {
			continue
		}
		if removed := removedValues(oldField.itemEnum.values, newField.itemEnum.values); len(removed) > 0 {
			context.report("api-enum-value-removed", "new", newField.itemEnum.segments,
				`Request field "`+newField.label+`[]" of `+context.label+" no longer accepts "+joinedValues(removed)+". Clients that send it are rejected.")
		}
	}
	return nil
}

func compareParameters(context comparison, oldPart operationPart, newPart operationPart) {
	for _, key := range newPart.parameters.Keys() {
		newParameter, _ := newPart.parameters.Get(key)
		oldParameter, hasOld := oldPart.parameters.Get(key)
		if newParameter.required && !(hasOld && oldParameter.required) {
			context.report("api-required-input", "new", newParameter.segments,
				"The "+newParameter.label+" of "+context.label+" is now required. Clients that omit it get a 400 response.")
		}
		if hasOld && requestTypeBreaks(oldParameter.paramType, newParameter.paramType) {
			context.report("api-type-changed", "new", newParameter.typeSegments,
				"The "+newParameter.label+" of "+context.label+" changed type from "+displayType(oldParameter.paramType)+" to "+displayType(newParameter.paramType)+
					". Clients that send "+displayType(oldParameter.paramType)+" are rejected.")
		}
		var oldValues any
		if hasOld {
			oldValues = oldParameter.enumValues
		}
		if removed := removedValues(oldValues, newParameter.enumValues); len(removed) > 0 {
			context.report("api-enum-value-removed", "new", newParameter.enumSegments,
				"The "+newParameter.label+" of "+context.label+" no longer accepts "+joinedValues(removed)+". Clients that send it are rejected.")
		}
		if !hasOld {
			continue
		}
		if removed := removedValues(oldParameter.itemEnum.values, newParameter.itemEnum.values); len(removed) > 0 {
			context.report("api-enum-value-removed", "new", newParameter.itemEnum.segments,
				"The "+newParameter.label+" of "+context.label+" no longer accepts "+joinedValues(removed)+" in its list. Clients that send it are rejected.")
		}
	}
}

// pathParameters finds the `{name}` tokens of a path template; an unterminated one is consumed once and left intact.
type pathToken struct {
	start, end int
	name       string
	closed     bool
}

func pathParameters(pathName string) []pathToken {
	var tokens []pathToken
	for index := 0; index < len(pathName); index++ {
		if pathName[index] != '{' {
			continue
		}
		end := index + 1
		for end < len(pathName) && pathName[end] != '}' {
			end++
		}
		if end == index+1 {
			continue
		}
		token := pathToken{start: index, name: pathName[index+1 : end]}
		if end < len(pathName) {
			token.closed = true
			end++
		}
		token.end = end
		tokens = append(tokens, token)
		index = end - 1
	}
	return tokens
}

func normalizePathTemplate(pathName string) string {
	var normalized strings.Builder
	last := 0
	for _, token := range pathParameters(pathName) {
		normalized.WriteString(pathName[last:token.start])
		if token.closed {
			normalized.WriteString("{}")
		} else {
			normalized.WriteString(pathName[token.start:token.end])
		}
		last = token.end
	}
	normalized.WriteString(pathName[last:])
	return normalized.String()
}

func pathParamPositions(pathName string) *jskit.Map[string, int] {
	positions := jskit.NewMap[string, int]()
	for _, token := range pathParameters(pathName) {
		if token.closed {
			positions.Set(token.name, positions.Len())
		}
	}
	return positions
}

// unmatchedTemplates maps each normalized template to its only unmatched path; ambiguous templates on either side
// cannot prove a rename.
func unmatchedTemplates(paths any, otherPaths any) *jskit.Map[string, *string] {
	templates := jskit.NewMap[string, *string]()
	for _, item := range entriesOf(paths) {
		if hasOwn(otherPaths, item.key) {
			continue
		}
		template := normalizePathTemplate(item.key)
		name := item.key
		if templates.Has(template) {
			templates.Set(template, nil)
		} else {
			templates.Set(template, &name)
		}
	}
	return templates
}

func renamedPaths(oldPaths any, newPaths any) map[string]string {
	matches := map[string]string{}
	added := unmatchedTemplates(newPaths, oldPaths)
	removed := unmatchedTemplates(oldPaths, newPaths)
	for _, template := range removed.Keys() {
		previous, _ := removed.Get(template)
		next, _ := added.Get(template)
		if previous != nil && next != nil {
			matches[*previous] = *next
		}
	}
	return matches
}

func operationParts(source operationSource, pathName string) operationPart {
	return operationPart{
		document:   source.document,
		responses:  successResponses(source.document, source.operation, source.operationSegments),
		body:       requestBodySchema(source.document, source.item, source.operation, source.pathSegments, source.operationSegments),
		parameters: parameterMap(source, pathParamPositions(pathName)),
	}
}

// objectPrototypeMember is what `paths[name]` reads from Object.prototype for a name the object does not own.
func objectPrototypeMember(name string) (any, bool) {
	switch name {
	case "__proto__":
		return newRecord(), true
	case "constructor", "hasOwnProperty", "isPrototypeOf", "propertyIsEnumerable", "toString", "valueOf", "toLocaleString",
		"__defineGetter__", "__defineSetter__", "__lookupGetter__", "__lookupSetter__":
		return true, true // a function: truthy and not a Path Item
	}
	return nil, false
}

func comparePaths(oldDocument *openAPISources, newDocument *openAPISources, reporter *openAPIReporter, section string) error {
	webhook := section == "webhooks"
	oldPaths := memberOf(oldDocument.entry.value, section)
	var newPaths any
	if !webhook || newDocument.jsonSchema31 {
		newPaths = memberOf(newDocument.entry.value, section)
	}
	var renames map[string]string
	if !webhook {
		renames = renamedPaths(oldPaths, newPaths)
	}
	for _, path := range entriesOf(oldPaths) {
		pathName := path.key
		oldPath := resolvePathItem(oldDocument, path.value, []string{oldDocument.entryFile, section, pathName})
		if oldPath == nil {
			continue
		}
		matchedPathName := pathName
		if renamed, ok := renames[pathName]; ok {
			matchedPathName = renamed
		}
		rawNewItem, ownNew := ownMember(newPaths, matchedPathName)
		if !ownNew {
			rawNewItem, _ = objectPrototypeMember(matchedPathName)
		}
		newPath := resolvePathItem(newDocument, rawNewItem, []string{newDocument.entryFile, section, matchedPathName})
		if truthy(rawNewItem) && newPath == nil {
			continue
		}
		matched := matchedPath{webhook: webhook, oldName: pathName, newName: matchedPathName, oldItem: oldPath, newItem: newPath}
		if err := compareOperations(oldDocument, newDocument, reporter, matched); err != nil {
			return err
		}
	}
	return nil
}

// matchedPath is one Path Item of the old document and what it corresponds to in the new one.
type matchedPath struct {
	webhook          bool
	oldName, newName string
	oldItem, newItem *pathItem
}

func compareOperations(oldDocument *openAPISources, newDocument *openAPISources, reporter *openAPIReporter, path matchedPath) error {
	webhook, pathName, matchedPathName := path.webhook, path.oldName, path.newName
	oldPath, newPath := path.oldItem, path.newItem
	newOperations := newPath.operations(newDocument)
	for _, oldOperation := range oldPath.operations(oldDocument) {
		prefix := ""
		if webhook {
			prefix = "Webhook "
		}
		label := prefix + oldOperation.method + " " + pathName
		matched := slices.IndexFunc(newOperations, func(operation pathOperation) bool { return operation.method == oldOperation.method })
		if matched == -1 {
			message := "Operation " + label + " was removed. Clients that call it get 404 or 405."
			if webhook {
				message = label + " was removed. Clients that rely on it stop receiving events."
			}
			reporter.report("api-removed-operation", "old", oldOperation.segments, message)
			continue
		}
		newOperation := newOperations[matched]
		context := comparison{reporter: reporter, label: label}
		oldPart := operationParts(operationSource{
			document:          oldDocument,
			item:              oldPath,
			operation:         oldOperation.value,
			pathSegments:      oldPath.segmentsFor("parameters"),
			operationSegments: oldOperation.segments,
		}, pathName)
		newPart := operationParts(operationSource{
			document:          newDocument,
			item:              newPath,
			operation:         newOperation.value,
			pathSegments:      newPath.segmentsFor("parameters"),
			operationSegments: newOperation.segments,
		}, matchedPathName)
		if err := compareResponses(context, oldPart, newPart); err != nil {
			return err
		}
		if err := compareRequestBody(context, oldPart, newPart); err != nil {
			return err
		}
		compareParameters(context, oldPart, newPart)
	}
	return nil
}

// compareOpenApi reports the breaking changes from oldText to newText; options are nil when the test passed none.
func compareOpenApi(oldText string, newText string, options *referenceOptions) (findings []*rule.Finding, err error) {
	defer recoverContractError(&err)
	oldDocument, err := createSources(oldText, "old", options)
	if err != nil {
		return nil, err
	}
	newDocument, err := createSources(newText, "new", options)
	if err != nil {
		return nil, err
	}
	reporter := &openAPIReporter{sources: map[string]*openAPISources{"old": oldDocument, "new": newDocument}, options: options}
	if err := comparePaths(oldDocument, newDocument, reporter, "paths"); err != nil {
		return nil, err
	}
	if oldDocument.jsonSchema31 {
		if err := comparePaths(oldDocument, newDocument, reporter, "webhooks"); err != nil {
			return nil, err
		}
	}
	return reporter.locateFindings(), nil
}
