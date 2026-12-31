// Trace evidence: repeated database spans in an OTLP export.
package evidencefrontendseo

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/datastoresevidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
)

func init() {
	rule.RegisterDirect(rule.Direct{
		Checker: "perf",
		Entry:   "inspectTraces",
		Unit:    unitID,
		Rules: []string{
			"duplicate-key-read",
			"redis-keys-scan",
			"redis-repeated-read",
			"repeated-db-span",
		},
		Run: replayInspectTraces,
	})
}

// TraceInspection is TraceInspection of traces.ts.
type TraceInspection struct {
	ScannedSpans    int             `json:"scannedSpans"`
	EligibleDbSpans int             `json:"eligibleDbSpans"`
	Findings        []*rule.Finding `json:"findings"`
}

const (
	defaultTraceThreshold = 5
	clientSpanKind        = 3
	maxCachedSignatures   = 128
	maxCachedCharacters   = 2048
	maxAttributeDepth     = 64
	rootParentID          = "0000000000000000"
)

var (
	traceSpanKinds = []string{
		"SPAN_KIND_UNSPECIFIED",
		"SPAN_KIND_INTERNAL",
		"SPAN_KIND_SERVER",
		"SPAN_KIND_CLIENT",
		"SPAN_KIND_PRODUCER",
		"SPAN_KIND_CONSUMER",
	}
	traceStatusCodes = []string{
		"STATUS_CODE_UNSET",
		"STATUS_CODE_OK",
		"STATUS_CODE_ERROR",
	}
	displaySystems = map[string]bool{
		"aws.dynamodb":         true,
		"dynamodb":             true,
		"cassandra":            true,
		"clickhouse":           true,
		"cockroachdb":          true,
		"couchbase":            true,
		"couchdb":              true,
		"elasticsearch":        true,
		"mariadb":              true,
		"microsoft.sql_server": true,
		"mongodb":              true,
		"mssql":                true,
		"mysql":                true,
		"neo4j":                true,
		"opensearch":           true,
		"oracle":               true,
		"postgresql":           true,
		"redis":                true,
		"sqlite":               true,
		"valkey":               true,
	}
	batchCommands = map[string]bool{
		"PIPELINE": true,
		"MULTI":    true,
		"BATCH":    true,
	}
	bulkOrCursorCommands = map[string]bool{
		"MGET":  true,
		"HMGET": true,
		"SCAN":  true,
		"HSCAN": true,
		"SSCAN": true,
		"ZSCAN": true,
	}
	reTraceID        = jsre.MustCompile(`^[a-f\d]{32}$`, "i")
	reSpanID         = jsre.MustCompile(`^[a-f\d]{16}$`, "i")
	reZeroID         = jsre.MustCompile(`^0+$`, "")
	reSummarySpace   = jsre.MustCompile(`\s`, "u")
	reDynamoGetItem  = jsre.MustCompile(`^(?:DynamoDB[./])?GetItem$`, "i")
	reMongoFind      = jsre.MustCompile(`^(?:find|findOne)$`, "i")
	reExactGetItem   = jsre.MustCompile(`^GetItem$`, "i")
	reLineBreak      = jsre.MustCompile(`[\r\n]`, "")
	reRedisCmdPrefix = jsre.MustCompile(`^\s*([a-z]+)(?:\s|$)`, "i")
	reRedisSpanName  = jsre.MustCompile(`^(?:(?:redis|valkey)[-.])?(GET|HGET|KEYS|MULTI|BATCH|PIPELINE|MGET|HMGET|[HSZ]?SCAN)(?:\s+\d+)?$`, "i")
)

func otlpRecords(value any, present bool, field string) ([]model.OtlpRecord, error) {
	if !present {
		return []model.OtlpRecord{}, nil
	}
	list, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("Expected an OTLP array of objects at %s.", field)
	}
	result := make([]model.OtlpRecord, 0, len(list))
	for _, item := range list {
		rec, ok := isRecord(item)
		if !ok {
			return nil, fmt.Errorf("Expected an OTLP array of objects at %s.", field)
		}
		result = append(result, rec)
	}
	return result, nil
}

func isInteger(value any) bool {
	switch typed := value.(type) {
	case float64:
		return !math.IsNaN(typed) && !math.IsInf(typed, 0) && typed == math.Trunc(typed)
	case int, int64:
		return true
	default:
		return false
	}
}

func validAttributeValue(value any, depth int) bool {
	if depth > maxAttributeDepth {
		return false
	}
	rec, ok := isRecord(value)
	if !ok {
		return false
	}
	keys := rec.Keys()
	if len(keys) == 0 {
		return true
	}
	if len(keys) != 1 {
		return false
	}
	field := keys[0]
	content, _ := rec.Get(field)
	switch field {
	case "stringValue", "bytesValue":
		_, ok := content.(string)
		return ok
	case "boolValue":
		_, ok := content.(bool)
		return ok
	case "stringValueStrindex":
		return isInteger(content)
	case "intValue":
		if _, ok := isSafeInteger(content); ok {
			return true
		}
		text, ok := content.(string)
		return ok && reLegacyInt.Test(text)
	case "doubleValue":
		if _, ok := content.(float64); ok {
			return true
		}
		text, ok := content.(string)
		return ok && (text == "NaN" || text == "Infinity" || text == "-Infinity")
	case "arrayValue":
		arrRec, ok := isRecord(content)
		if !ok {
			return false
		}
		valuesRaw, hasValues := arrRec.Get("values")
		if !hasValues {
			return true
		}
		values, ok := valuesRaw.([]any)
		if !ok {
			return false
		}
		for _, entry := range values {
			if !validAttributeValue(entry, depth+1) {
				return false
			}
		}
		return true
	case "kvlistValue":
		kvRec, ok := isRecord(content)
		if !ok {
			return false
		}
		valuesRaw, hasValues := kvRec.Get("values")
		if !hasValues {
			return true
		}
		values, ok := valuesRaw.([]any)
		if !ok {
			return false
		}
		for _, entry := range values {
			entryRec, ok := isRecord(entry)
			if !ok {
				return false
			}
			keyRaw, _ := entryRec.Get("key")
			if _, ok := keyRaw.(string); !ok {
				return false
			}
			valRaw, _ := entryRec.Get("value")
			if !validAttributeValue(valRaw, depth+1) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func toOtlpValue(raw model.OtlpRecord) model.OtlpValue {
	var out model.OtlpValue
	if v, ok := raw.Get("stringValue"); ok {
		if s, ok := v.(string); ok {
			out.StringValue = &s
		}
	}
	if v, ok := raw.Get("intValue"); ok {
		out.IntValue = v
	}
	if v, ok := raw.Get("boolValue"); ok {
		if b, ok := v.(bool); ok {
			out.BoolValue = &b
		}
	}
	if v, ok := raw.Get("doubleValue"); ok {
		out.DoubleValue = v
	}
	if v, ok := raw.Get("arrayValue"); ok {
		if arrRec, ok := isRecord(v); ok {
			out.ArrayValue = toOtlpArray(arrRec)
		}
	}
	return out
}

// The entries of an OTLP arrayValue or kvlistValue.
func nestedValues(container model.OtlpRecord) ([]any, bool) {
	raw, _ := container.Get("values")
	values, ok := raw.([]any)
	return values, ok
}

func toOtlpArray(container model.OtlpRecord) *model.OtlpArrayValue {
	array := &model.OtlpArrayValue{}
	items, ok := nestedValues(container)
	if !ok {
		return array
	}
	array.Values = make([]model.OtlpValue, 0, len(items))
	for _, item := range items {
		if itemRec, ok := isRecord(item); ok {
			array.Values = append(array.Values, toOtlpValue(itemRec))
		}
	}
	return array
}

func readRawAttributes(list any, present bool, field string) (*jskit.Map[string, model.OtlpRecord], error) {
	if !present {
		return jskit.NewMap[string, model.OtlpRecord](), nil
	}
	entries, ok := list.([]any)
	if !ok {
		return nil, fmt.Errorf("Expected an OTLP array of objects at %s.", field)
	}
	attributes := jskit.NewMap[string, model.OtlpRecord]()
	for _, item := range entries {
		rec, ok := isRecord(item)
		if !ok {
			return nil, fmt.Errorf("Invalid OTLP attribute at %s.", field)
		}
		keyRaw, _ := rec.Get("key")
		key, ok := keyRaw.(string)
		if !ok || key == "" {
			return nil, fmt.Errorf("Invalid OTLP attribute at %s.", field)
		}
		valRaw, _ := rec.Get("value")
		if !validAttributeValue(valRaw, 0) {
			return nil, fmt.Errorf("Invalid OTLP attribute at %s.", field)
		}
		attributes.Set(key, valRaw.(model.OtlpRecord))
	}
	if attributes.Len() != len(entries) {
		return nil, fmt.Errorf("Duplicate OTLP attribute at %s.", field)
	}
	return attributes, nil
}

// True when the attributes have the given keys in the same order, so they need no full read.
func repeatsNonDatabaseKeys(entries []any, keys []string) (bool, error) {
	for index, key := range keys {
		rec, ok := isRecord(entries[index])
		if !ok {
			return false, nil
		}
		if keyRaw, _ := rec.Get("key"); keyRaw != key {
			return false, nil
		}
		valRaw, _ := rec.Get("value")
		if !validAttributeValue(valRaw, 0) {
			return false, fmt.Errorf("Invalid OTLP attribute at span.attributes.")
		}
	}
	return true, nil
}

func readSpanAttributes(list any, present bool, state *model.TraceState) (model.OtlpAttributes, error) {
	keys := state.NonDatabaseKeys
	if entries, ok := list.([]any); ok && present && keys != nil && len(entries) == len(keys) {
		repeated, err := repeatsNonDatabaseKeys(entries, keys)
		if err != nil || repeated {
			return nil, err
		}
	}
	rawAttrs, err := readRawAttributes(list, present, "span.attributes")
	if err != nil {
		return nil, err
	}
	if rawAttrs.Has("db.system.name") || rawAttrs.Has("db.system") || rawAttrs.Has("rpc.service") {
		attrs := jskit.NewMap[string, model.OtlpValue]()
		rawAttrs.Each(func(key string, val model.OtlpRecord) {
			attrs.Set(key, toOtlpValue(val))
		})
		return attrs, nil
	}
	state.NonDatabaseKeys = rawAttrs.Keys()
	return nil, nil
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func canonicalizeAttributeValue(value model.OtlpRecord) any {
	if arrRaw, ok := value.Get("arrayValue"); ok {
		if arrRec, ok := isRecord(arrRaw); ok {
			return canonicalArrayValue(arrRec)
		}
	}
	if kvRaw, ok := value.Get("kvlistValue"); ok {
		if kvRec, ok := isRecord(kvRaw); ok {
			return canonicalKvlistValue(kvRec)
		}
	}
	obj := rule.NewObject()
	value.Each(func(k string, v any) {
		obj.Set(k, v)
	})
	return obj
}

func canonicalArrayValue(container model.OtlpRecord) *rule.Object {
	items, _ := nestedValues(container)
	values := make([]any, 0, len(items))
	for _, entry := range items {
		if entryRec, ok := isRecord(entry); ok {
			values = append(values, canonicalizeAttributeValue(entryRec))
		}
	}
	return rule.NewObject().Set("arrayValue", rule.NewObject().Set("values", values))
}

func canonicalKvlistValue(container model.OtlpRecord) *rule.Object {
	var entries []model.OtlpRecord
	items, _ := nestedValues(container)
	for _, entry := range items {
		if entryRec, ok := isRecord(entry); ok {
			entries = append(entries, entryRec)
		}
	}
	jskit.SortStable(entries, func(left, right model.OtlpRecord) int {
		lk, _ := left.Get("key")
		rk, _ := right.Get("key")
		ls, _ := lk.(string)
		rs, _ := rk.(string)
		return jskit.CompareStrings(ls, rs)
	})
	outEntries := make([]any, 0, len(entries))
	for _, entry := range entries {
		k, _ := entry.Get("key")
		v, _ := entry.Get("value")
		item := rule.NewObject().Set("key", k)
		if vRec, ok := isRecord(v); ok {
			item.Set("value", canonicalizeAttributeValue(vRec))
		} else {
			item.Set("value", v)
		}
		outEntries = append(outEntries, item)
	}
	return rule.NewObject().Set("kvlistValue", rule.NewObject().Set("values", outEntries))
}

func resourceIdentity(resource any, present bool) (string, error) {
	if present {
		if _, ok := isRecord(resource); !ok {
			return "", fmt.Errorf("Invalid OTLP resource.")
		}
	}
	var attrsRaw any
	var hasAttrs bool
	if rec, ok := isRecord(resource); ok {
		attrsRaw, hasAttrs = rec.Get("attributes")
	}
	attributes, err := readRawAttributes(attrsRaw, hasAttrs, "resource.attributes")
	if err != nil {
		return "", err
	}
	keys := attributes.Keys()
	jskit.SortStrings(keys)
	ordered := make([]any, 0, len(keys))
	for _, key := range keys {
		val, _ := attributes.Get(key)
		ordered = append(ordered, []any{key, canonicalizeAttributeValue(val)})
	}
	return sha256Hex(jskit.JSONStringify(ordered)), nil
}

func traceIDField(value any, pattern *jsre.Regexp, field string) (string, error) {
	text, ok := value.(string)
	if !ok || !pattern.Test(text) || reZeroID.Test(text) {
		return "", fmt.Errorf("Invalid OTLP %s.", field)
	}
	return strings.ToLower(text), nil
}

func operationIdentity(attributes model.OtlpAttributes, system string, spanName any) []string {
	text := datastoresevidence.Text(attributes, "db.query.text", "db.statement")
	summary := jskit.Trim(datastoresevidence.Text(attributes, "db.query.summary"))
	operation := datastoresevidence.Text(attributes, "db.operation.name", "db.operation")
	collection := datastoresevidence.Text(
		attributes,
		"db.collection.name",
		"db.mongodb.collection",
		"db.sql.table",
		"db.cassandra.table",
	)
	if text != "" {
		return []string{"statement", jskit.Trim(text), operation, collection}
	}
	if summary != "" && (reSummarySpace.Test(summary) || collection != "") {
		return []string{"summary", summary, operation, collection}
	}
	if operation != "" && collection != "" {
		return []string{"collection", operation, collection}
	}
	if system == "aws.dynamodb" || system == "dynamodb" {
		var method any = operation
		if operation == "" {
			if rpcMethod := datastoresevidence.Text(attributes, "rpc.method"); rpcMethod != "" {
				method = rpcMethod
			} else {
				method = spanName
			}
		}
		var tables []model.OtlpValue
		if v, ok := attributes.Get("aws.dynamodb.table_names"); ok && v.ArrayValue != nil {
			tables = v.ArrayValue.Values
		}
		if methodStr, ok := method.(string); ok && reDynamoGetItem.Test(methodStr) {
			table := collection
			if table == "" && len(tables) == 1 && tables[0].StringValue != nil {
				table = *tables[0].StringValue
			}
			if table != "" {
				return []string{"collection", "GetItem", table}
			}
		}
	}
	namespace := datastoresevidence.Text(attributes, "db.namespace", "db.name")
	if namespace != "" &&
		((system == "mongodb" && reMongoFind.Test(operation)) ||
			((system == "aws.dynamodb" || system == "dynamodb") && reExactGetItem.Test(operation))) {
		return []string{"namespace-read", strings.ToLower(operation)}
	}
	return nil
}

// Compare decimal strings from any exporter with the same safe integers as the TypeScript reader.
func normalizeRedisDatabaseIndex(attributes model.OtlpAttributes) {
	const key = "db.redis.database_index"
	const safeIntegerBits = 53
	index, ok := attributes.Get(key)
	if !ok {
		return
	}
	text, _ := index.IntValue.(string)
	if index.StringValue != nil {
		text = *index.StringValue
	}
	if text == "" {
		return
	}
	if parsed, err := strconv.ParseUint(text, 10, safeIntegerBits); err == nil {
		attributes.Set(key, model.OtlpValue{IntValue: float64(parsed)})
	}
}

func redisCommand(attributes model.OtlpAttributes, spanName any) string {
	operation := datastoresevidence.Text(attributes, "db.operation.name", "db.operation")
	text := datastoresevidence.Text(attributes, "db.query.text", "db.statement")
	command := operation
	if command == "" {
		command = text
	}
	if command != "" {
		if reLineBreak.Test(command) {
			return ""
		}
		if match := reRedisCmdPrefix.Exec(command); match != nil {
			if g, ok := match.Group(1); ok {
				return strings.ToUpper(g)
			}
		}
		return ""
	}
	summary := datastoresevidence.Text(attributes, "db.query.summary")
	name := summary
	if name == "" {
		if s, ok := spanName.(string); ok {
			name = s
		}
	}
	if match := reRedisSpanName.Exec(jskit.Trim(name)); match != nil {
		if g, ok := match.Group(1); ok {
			return strings.ToUpper(g)
		}
	}
	return ""
}

func redisOperation(command string, attributes model.OtlpAttributes, system string) []string {
	if command == "KEYS" {
		return []string{"redis-keys-scan", command}
	}
	if command == "GET" || command == "HGET" {
		return []string{"redis-repeated-read", command}
	}
	if bulkOrCursorCommands[command] {
		return nil
	}
	return operationIdentity(attributes, system, nil)
}

func otlpScalarString(value any) string {
	if value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return jskit.NumberToString(typed)
	case int:
		return jskit.NumberToString(float64(typed))
	case int64:
		return jskit.NumberToString(float64(typed))
	default:
		return fmt.Sprint(typed)
	}
}

func databaseIdentity(attributes model.OtlpAttributes, system string) []any {
	port, hasPort := attributes.Get("server.port")
	if !hasPort {
		port, hasPort = attributes.Get("net.peer.port")
	}
	namespace := datastoresevidence.Text(attributes, "db.namespace", "db.name", "db.cassandra.keyspace")
	if namespace == "" {
		if dbIdx, ok := attributes.Get("db.redis.database_index"); ok && dbIdx.IntValue != nil {
			namespace = otlpScalarString(dbIdx.IntValue)
		}
	}
	portText := ""
	if hasPort {
		if port.IntValue != nil {
			portText = otlpScalarString(port.IntValue)
		} else if port.StringValue != nil {
			portText = *port.StringValue
		}
	}
	var dynamo any
	if system == "aws.dynamodb" || system == "dynamodb" {
		dynamo = []any{
			datastoresevidence.Text(attributes, "cloud.region"),
			datastoresevidence.Text(attributes, "cloud.account.id"),
		}
	}
	return []any{
		system,
		namespace,
		datastoresevidence.Text(attributes, "server.address", "net.peer.name", "net.peer.ip", "network.peer.address"),
		portText,
		datastoresevidence.Text(attributes, "db.connection_string"),
		dynamo,
	}
}

func signatureFingerprint(signature string, cache *jskit.Map[string, string]) string {
	if cached, ok := cache.Get(signature); ok {
		return cached
	}
	fingerprint := sha256Hex(signature)
	if len(signature) <= maxCachedCharacters {
		if cache.Len() == maxCachedSignatures {
			for _, k := range cache.Keys() {
				cache.Delete(k)
			}
		}
		cache.Set(signature, fingerprint)
	}
	return fingerprint
}

// The position of an OTLP enum value written as its name or its number.
func enumPosition(value any, names []string) (int, bool) {
	if name, ok := value.(string); ok {
		position := slices.Index(names, name)
		return max(position, 0), position >= 0
	}
	number, ok := value.(float64)
	if !ok || !isInteger(number) || number < 0 || int(number) >= len(names) {
		return 0, false
	}
	return int(number), true
}

func normalizeAndValidateSpan(rawSpan model.OtlpRecord) (kind int, hasKind bool, statusCode int, hasStatusCode bool, err error) {
	if kindRaw, ok := rawSpan.Get("kind"); ok {
		kind, hasKind = enumPosition(kindRaw, traceSpanKinds)
		if !hasKind {
			return 0, false, 0, false, fmt.Errorf("Invalid OTLP numeric span kind.")
		}
	}
	if statusRaw, ok := rawSpan.Get("status"); ok {
		statusRec, ok := isRecord(statusRaw)
		if !ok {
			return 0, false, 0, false, fmt.Errorf("Invalid OTLP span status.")
		}
		if codeRaw, hasCode := statusRec.Get("code"); hasCode {
			statusCode, hasStatusCode = enumPosition(codeRaw, traceStatusCodes)
			if !hasStatusCode {
				return 0, false, 0, false, fmt.Errorf("Invalid OTLP span status.")
			}
		}
	}
	return kind, hasKind, statusCode, hasStatusCode, nil
}

func resolveParentSpanID(parent any, present bool, state *model.TraceState) (string, error) {
	if !present || parent == "" || parent == rootParentID {
		return "", nil
	}
	if state.LastParentID == "" || parent != state.LastParentID {
		parsed, err := traceIDField(parent, reSpanID, "parentSpanId")
		if err != nil {
			return "", err
		}
		state.LastParentID = parsed
	}
	return state.LastParentID, nil
}

func databaseSystem(attributes model.OtlpAttributes) string {
	system := datastoresevidence.Text(attributes, "db.system.name", "db.system")
	if system == "" &&
		datastoresevidence.Text(attributes, "rpc.service") == "DynamoDB" &&
		datastoresevidence.Text(attributes, "rpc.system.name", "rpc.system") == "aws-api" {
		return "aws.dynamodb"
	}
	return system
}

// databaseSpan is what one span contributes to its repeated-span group.
type databaseSpan struct {
	key, traceID, parentSpanID, spanID string
	system, resource, command          string
	operation                          []string
	timed                              perfmisc.TimedSpan
}

func recordTraceGroup(groups *jskit.Map[string, *model.RepeatedSpanGroup], span databaseSpan) *model.RepeatedSpanGroup {
	if existing, ok := groups.Get(span.key); ok {
		existing.Count++
		existing.Timing.(*perfmisc.SpanTiming).Add(span.timed)
		return existing
	}
	timing := perfmisc.NewSpanTiming()
	timing.Add(span.timed)
	signatureKind := span.operation[0]
	isRead := signatureKind == "redis-repeated-read"
	ruleID := "repeated-db-span"
	if isRead || signatureKind == "redis-keys-scan" {
		ruleID = signatureKind
	}
	displaySystem := "other"
	if displaySystems[span.system] {
		displaySystem = span.system
	}
	var batchParent *string
	readCommand := ""
	if isRead {
		bp := span.resource + span.traceID + span.parentSpanID
		batchParent = &bp
		readCommand = span.command
	}
	group := &model.RepeatedSpanGroup{
		DuplicateReadGroup: model.DuplicateReadGroup{
			TraceID:      span.traceID,
			ParentSpanID: span.parentSpanID,
			System:       displaySystem,
			Count:        1,
		},
		RuleID:        ruleID,
		ExampleSpanID: span.spanID,
		BatchParent:   batchParent,
		SignatureKind: signatureKind,
		ReadCommand:   readCommand,
		Timing:        timing,
	}
	groups.Set(span.key, group)
	return group
}

func addTraceSpan(rawSpan model.OtlpRecord, resource string, state *model.TraceState) error {
	traceIDRaw, _ := rawSpan.Get("traceId")
	if state.LastTraceID == "" || traceIDRaw != state.LastTraceID {
		parsed, err := traceIDField(traceIDRaw, reTraceID, "traceId")
		if err != nil {
			return err
		}
		state.LastTraceID = parsed
	}
	traceID := state.LastTraceID

	spanIDRaw, _ := rawSpan.Get("spanId")
	spanID, err := traceIDField(spanIDRaw, reSpanID, "spanId")
	if err != nil {
		return err
	}

	parentRaw, hasParent := rawSpan.Get("parentSpanId")
	parentSpanID, err := resolveParentSpanID(parentRaw, hasParent, state)
	if err != nil {
		return err
	}

	attrsRaw, hasAttrs := rawSpan.Get("attributes")
	attributes, err := readSpanAttributes(attrsRaw, hasAttrs, state)
	if err != nil {
		return err
	}

	kind, hasKind, statusCode, hasStatusCode, err := normalizeAndValidateSpan(rawSpan)
	if err != nil {
		return err
	}
	if attributes == nil {
		return nil
	}

	system := databaseSystem(attributes)
	if system == "" {
		return nil
	}
	spanName, _ := rawSpan.Get("name")
	isRedis := system == "redis" || system == "valkey"
	command := ""
	if isRedis {
		normalizeRedisDatabaseIndex(attributes)
		command = redisCommand(attributes, spanName)
	}
	isRedisBatch := isRedis &&
		(batchCommands[command] ||
			attributes.Has("db.redis.pipeline_length") ||
			attributes.Has("db.operation.batch.size"))

	startTime, _ := rawSpan.Get("startTimeUnixNano")
	endTime, _ := rawSpan.Get("endTimeUnixNano")
	var status *model.OtlpStatus
	if hasStatusCode {
		code := statusCode
		status = &model.OtlpStatus{Code: &code}
	}
	observed := model.OtlpObservedSpan{
		Status:            status,
		StartTimeUnixNano: startTime,
		EndTimeUnixNano:   endTime,
	}
	duplicateReads := state.DuplicateReads.(*datastoresevidence.DuplicateReads)
	fingerprint, hasFingerprint := duplicateReads.Observe(traceID, observed, attributes, datastoresevidence.ObservedCall{
		System:  system,
		Command: command,
		IsBatch: isRedisBatch,
	})
	if isRedisBatch {
		state.BatchParents.Add(resource + traceID + spanID)
		return nil
	}
	if (hasKind && kind != 0 && kind != clientSpanKind) || (parentSpanID == "" && command != "KEYS") {
		return nil
	}
	var operation []string
	if isRedis {
		operation = redisOperation(command, attributes, system)
	} else {
		operation = operationIdentity(attributes, system, spanName)
	}
	if operation == nil {
		return nil
	}
	identity := traceID + spanID
	if state.Seen.Has(identity) {
		return nil
	}
	state.Seen.Add(identity)

	opAny := make([]any, len(operation))
	for i, s := range operation {
		opAny[i] = s
	}
	signature := jskit.JSONStringify([]any{resource, databaseIdentity(attributes, system), opAny})
	key := traceID + parentSpanID + signatureFingerprint(signature, state.Signatures)
	group := recordTraceGroup(state.Groups, databaseSpan{
		key:          key,
		traceID:      traceID,
		parentSpanID: parentSpanID,
		spanID:       spanID,
		system:       system,
		resource:     resource,
		command:      command,
		operation:    operation,
		timed:        perfmisc.TimedSpan{StartTimeUnixNano: startTime, EndTimeUnixNano: endTime},
	})
	if hasFingerprint && group != nil {
		duplicateReads.Record(fingerprint, key, &group.DuplicateReadGroup, spanID, observed)
	}
	return nil
}

func traceGroupMessage(ruleID string, count int, signatureKind string, readCommand string) string {
	if ruleID == "redis-keys-scan" {
		return "KEYS walks the whole keyspace in one command and blocks Redis while it runs. Iterate with `scanIterator({ MATCH, COUNT })` (`scanStream` in ioredis) instead; results may repeat or change during iteration."
	}
	if ruleID == "redis-repeated-read" {
		alternative := "`hmGet(key, fields)` for fields of one hash"
		if readCommand == "GET" {
			alternative = "`mGet(keys)`"
		}
		return fmt.Sprintf("%d sibling %s operations each cost a network round trip. Use %s or one pipeline; check ordering, error handling and cluster slots.", count, readCommand, alternative)
	}
	if signatureKind == "namespace-read" {
		return fmt.Sprintf("%d sibling reads ran the same operation in one namespace, one round trip each. Combine them into one query, for example with an $in or IN (...) filter, if their predicates allow it.", count)
	}
	return fmt.Sprintf("%d sibling database calls share one operation signature, one round trip each. Batch them into one statement such as WHERE id = ANY($1), or reuse a shared result, if behavior allows it.", count)
}

func traceImpactObject(impact *model.LoopImpact) *rule.Object {
	return rule.NewObject().
		Set("kind", string(impact.Kind)).
		Set("measured", impact.Measured).
		Set("before", impact.Before).
		Set("after", impact.After).
		Set("unit", impact.Unit).
		Set("method", impact.Method)
}

// InspectTraces is inspectTraces(document, { threshold }) of traces.ts.
func InspectTraces(document any, threshold int) (*TraceInspection, error) {
	if threshold < 2 || float64(threshold) > maxSafeInteger {
		return nil, fmt.Errorf("Trace threshold must be an integer of at least 2.")
	}
	duplicateReads := datastoresevidence.NewDuplicateReads()
	state := &model.TraceState{
		Seen:           jskit.NewSet[string](),
		Groups:         jskit.NewMap[string, *model.RepeatedSpanGroup](),
		Signatures:     jskit.NewMap[string, string](),
		BatchParents:   jskit.NewSet[string](),
		DuplicateReads: duplicateReads,
	}
	scannedSpans := 0
	inspectBatch := func(batch model.OtlpRecord) error {
		resRaw, hasRes := batch.Get("resource")
		resource, err := resourceIdentity(resRaw, hasRes)
		if err != nil {
			return err
		}
		scopeRaw, hasScope := batch.Get("scopeSpans")
		scopes, err := otlpRecords(scopeRaw, hasScope, "scopeSpans")
		if err != nil {
			return err
		}
		for _, scope := range scopes {
			spansRaw, hasSpans := scope.Get("spans")
			spans, err := otlpRecords(spansRaw, hasSpans, "spans")
			if err != nil {
				return err
			}
			scannedSpans += len(spans)
			for _, span := range spans {
				if err := addTraceSpan(span, resource, state); err != nil {
					return err
				}
			}
		}
		return nil
	}
	isLegacy, err := legacyTraceBatches(document, inspectBatch)
	if err != nil {
		return nil, err
	}
	if !isLegacy {
		docRec, ok := isRecord(document)
		if !ok {
			return nil, fmt.Errorf("Expected an OTLP, Jaeger, or Zipkin trace export.")
		}
		rsRaw, hasRS := docRec.Get("resourceSpans")
		batches, err := otlpRecords(rsRaw, hasRS, "resourceSpans")
		if err != nil {
			return nil, err
		}
		for _, batch := range batches {
			if err := inspectBatch(batch); err != nil {
				return nil, err
			}
		}
	}
	eligibleDbSpans := state.Seen.Len()
	findings, coveredGroups := duplicateReads.Results()
	state.Groups.Each(func(_ string, storedGroup *model.RepeatedSpanGroup) {
		if coveredGroups.Has(&storedGroup.DuplicateReadGroup) {
			return
		}
		if storedGroup.BatchParent != nil && state.BatchParents.Has(*storedGroup.BatchParent) {
			eligibleDbSpans -= storedGroup.Count
			return
		}
		if storedGroup.Count >= threshold || storedGroup.RuleID == "redis-keys-scan" {
			finding := rule.EmptyFinding()
			finding.Set("ruleId", storedGroup.RuleID).
				Set("traceId", storedGroup.TraceID).
				Set("parentSpanId", storedGroup.ParentSpanID).
				Set("exampleSpanId", storedGroup.ExampleSpanID).
				Set("system", storedGroup.System).
				Set("count", storedGroup.Count).
				Set("message", traceGroupMessage(storedGroup.RuleID, storedGroup.Count, storedGroup.SignatureKind, storedGroup.ReadCommand))
			if storedGroup.RuleID != "redis-keys-scan" {
				if impact := storedGroup.Timing.(*perfmisc.SpanTiming).Impact(); impact != nil {
					finding.Set("impact", traceImpactObject(impact))
				}
			}
			findings = append(findings, finding)
		}
	})
	return &TraceInspection{
		ScannedSpans:    scannedSpans,
		EligibleDbSpans: eligibleDbSpans,
		Findings:        findings,
	}, nil
}

func replayInspectTraces(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, ok := call.Files[call.Target]
	if !ok {
		return nil, rule.Unsupported("inspectTraces golden has no target file %s", call.Target)
	}
	document, err := jskit.JSONParse(text)
	if err != nil {
		return nil, err
	}
	threshold := defaultTraceThreshold
	if raw, ok := call.Arguments["threshold"]; ok {
		var parsed float64
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("Trace threshold must be an integer of at least 2.")
		}
		intVal, safe := isSafeInteger(parsed)
		if !safe || intVal < 2 {
			return nil, fmt.Errorf("Trace threshold must be an integer of at least 2.")
		}
		threshold = int(intVal)
	}
	inspection, err := InspectTraces(document, threshold)
	if err != nil {
		return nil, err
	}
	return inspection.Findings, nil
}
