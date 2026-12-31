// Cache read evidence: finds repeated reads in traces that a cache could serve.
package datastoresevidence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
)

// lookupValue is LookupValue: the single-row lookup of a read, the kind of its key and the key.
type lookupValue struct {
	kind  string
	value string
}

// duplicateCandidate is DuplicateCandidate.
type duplicateCandidate struct {
	group         *model.DuplicateReadGroup
	exampleSpanID string
	count         int
	timing        *perfmisc.SpanTiming
}

const (
	cacheReadsIdentifier = "[a-z_][a-z0-9_]*"
	bindPrefix           = "db.query.parameter."
)

var (
	sqlSystems    = []string{"postgresql", "mysql", "mariadb", "sqlite", "mssql", "microsoft.sql_server"}
	redisReads    = []string{"HGET", "HMGET", "MGET", "EXISTS", "KEYS", "SCAN", "HSCAN", "SSCAN", "ZSCAN"}
	reservedValue = jsre.MustCompile(`redact|mask|hidden|placeholder|obfuscat|saniti[sz]|anonymous|unknown|null|censor|\.\.\.`, "i")
	simpleValue   = jsre.MustCompile(`^[a-z0-9_:/.-]+$`, "i")
	simpleLookup  = jsre.MustCompile(
		`^\s*select\s+`+cacheReadsIdentifier+`(?:\s*,\s*`+cacheReadsIdentifier+`)*\s+from\s+`+cacheReadsIdentifier+`(?:\.`+cacheReadsIdentifier+`)?\s+where\s+`+cacheReadsIdentifier+`\s*=\s*(\$1|\?|%s|@[a-z_][a-z0-9_]*)\s*;?\s*$`,
		"i",
	)
	contextExpression = jsre.MustCompile(`\b(?:current_(?:date|time|timestamp|user|role|catalog|schema)|session_user|system_user|localtimestamp|localtime|sysdate|user)\b`, "i")

	plainSelectShape     = jsre.MustCompile(`^select\s[\w.,*?$=\s]+;?$`, "i")
	plainSelectFrom      = jsre.MustCompile(`\bfrom\b`, "i")
	plainSelectForbidden = jsre.MustCompile(`\b(?:into|for|lock|update|next|nextval|insert|delete|merge|call|exec|execute)\b`, "i")
	redisGetStatement    = jsre.MustCompile(`^\s*GET[ \t]+([^\s]+)\s*$`, "i")
	mongoReadOperation   = jsre.MustCompile(`^(find|findOne|getMore)$`, "i")
	dynamoReadOperation  = jsre.MustCompile(`^(GetItem|BatchGetItem)$`, "i")
	selectOperation      = jsre.MustCompile(`^SELECT$`, "i")
	pathSeparator        = jsre.MustCompile(`[/\\]`, "")
	memoryNamespace      = jsre.MustCompile(`:memory:|mode=memory`, "i")
	maskedContext        = jsre.MustCompile(`(?:\*{2,}|\[filtered\]|^[?*]+$)`, "i")
)

// A plain projection, join or limited read need not be a cache candidate to preserve
// other candidates. Keep functions, comments, assignments and multi-statements opaque.
func plainSelect(attributes model.OtlpAttributes) bool {
	statement := jskit.Trim(Text(attributes, "db.query.text", "db.statement"))
	return plainSelectShape.Test(statement) &&
		plainSelectFrom.Test(statement) &&
		!plainSelectForbidden.Test(statement)
}

// These canonical fields already participate in the database/operation group,
// the explicit-target check, or the independently validated lookup.
func isGroupedField(key string) bool {
	return key == "db.system.name" || key == "db.namespace" || key == "db.query.text" || key == "db.statement"
}

// Text is text.
func Text(attributes model.OtlpAttributes, keys ...string) string {
	for _, key := range keys {
		value, ok := attributes.Get(key)
		if ok && value.StringValue != nil && *value.StringValue != "" && jskit.Trim(*value.StringValue) != "" {
			return *value.StringValue
		}
	}
	return ""
}

func concrete(value string) bool {
	return simpleValue.Test(value) && !reservedValue.Test(value)
}

// numberText is String(value) for the number or decimal string an OTLP integer arrives as.
func numberText(value any) string {
	switch typed := value.(type) {
	case float64:
		return jskit.NumberToString(typed)
	case string:
		return typed
	}
	return ""
}

// The recorded bind value of a lookup parameter, or nil when it is redacted or missing.
func bindValue(value model.OtlpValue) *lookupValue {
	if value.IntValue != nil {
		return &lookupValue{kind: "int", value: numberText(value.IntValue)}
	}
	if value.StringValue != nil && concrete(*value.StringValue) {
		return &lookupValue{kind: "string", value: *value.StringValue}
	}
	return nil
}

// sqlLookup: defined false is undefined (a different query shape). A defined nil lookup is null: an ambiguous lookup,
// which must still block cache advice even if the statement otherwise looks read-only.
func sqlLookup(attributes model.OtlpAttributes, system string) (lookup *lookupValue, defined bool) {
	statement := Text(attributes, "db.query.text", "db.statement")
	match := simpleLookup.Exec(statement)
	if match == nil {
		return nil, false
	}
	if contextExpression.Test(statement) {
		return nil, true
	}
	placeholder, _ := match.Group(1)
	parameterName := "0"
	if strings.HasPrefix(placeholder, "@") {
		parameterName = placeholder[1:]
	}
	if placeholder == "$1" && system != "postgresql" {
		return nil, true
	}
	if placeholder == "%s" && !slices.Contains([]string{"postgresql", "mysql", "mariadb"}, system) {
		return nil, true
	}
	if strings.HasPrefix(placeholder, "@") && !slices.Contains([]string{"mssql", "microsoft.sql_server", "sqlite"}, system) {
		return nil, true
	}
	if placeholder == "?" && !slices.Contains([]string{"mysql", "mariadb", "sqlite"}, system) {
		return nil, true
	}
	parameterKey := bindPrefix + parameterName
	parameter, found := attributes.Get(parameterKey)
	if !found {
		return nil, true
	}
	parameterValue := bindValue(parameter)
	if parameterValue == nil {
		return nil, true
	}
	for _, key := range attributes.Keys() {
		if strings.HasPrefix(key, bindPrefix) && key != parameterKey {
			return nil, true
		}
	}
	return parameterValue, true
}

func redisLookup(attributes model.OtlpAttributes) *lookupValue {
	statement := Text(attributes, "db.query.text", "db.statement")
	match := redisGetStatement.Exec(statement)
	if match == nil {
		return nil
	}
	key, _ := match.Group(1)
	if !concrete(key) {
		return nil
	}
	return &lookupValue{kind: "key", value: key}
}

func explicitTarget(attributes model.OtlpAttributes, system string) bool {
	redis := system == "redis" || system == "valkey"
	namespace := Text(attributes, "db.namespace", "db.name")
	if namespace == "" && redis {
		if databaseIndex, ok := attributes.Get("db.redis.database_index"); ok {
			namespace = numberText(databaseIndex.IntValue)
		}
	}
	if !knownContextString(namespace) {
		return false
	}
	if system == "sqlite" {
		return pathSeparator.Test(namespace) && !memoryNamespace.Test(namespace)
	}
	return knownContextString(
		Text(attributes, "server.address", "net.peer.name", "net.peer.ip", "network.peer.address", "db.connection_string"),
	)
}

func knownContextString(value string) bool {
	return jskit.Trim(value) != "" && !reservedValue.Test(value) && !maskedContext.Test(value)
}

// otlpValueShape is an OtlpValue with its members in the order JSON.stringify of the TypeScript object lists them.
type otlpValueShape struct {
	StringValue *string         `json:"stringValue,omitempty"`
	IntValue    any             `json:"intValue,omitempty"`
	BoolValue   *bool           `json:"boolValue,omitempty"`
	DoubleValue any             `json:"doubleValue,omitempty"`
	ArrayValue  *otlpArrayShape `json:"arrayValue,omitempty"`
}

type otlpArrayShape struct {
	Values []otlpValueShape `json:"values"`
}

func shapeOfValue(value model.OtlpValue) otlpValueShape {
	shape := otlpValueShape{
		StringValue: value.StringValue, IntValue: value.IntValue, BoolValue: value.BoolValue, DoubleValue: value.DoubleValue,
	}
	if value.ArrayValue != nil {
		shape.ArrayValue = &otlpArrayShape{Values: []otlpValueShape{}}
		for _, item := range value.ArrayValue.Values {
			shape.ArrayValue.Values = append(shape.ArrayValue.Values, shapeOfValue(item))
		}
	}
	return shape
}

// identityFingerprint returns ok false where the TS returns null. The digest only has to separate equal from different
// contexts: it is a grouping key and never reaches a finding, so Go's JSON encoding stands in for JSON.stringify.
func identityFingerprint(attributes model.OtlpAttributes, lookup *lookupValue) (fingerprint string, ok bool) {
	// Application-defined context can use any name. Compare recorded scalar
	// metadata rather than guessing which keys carry identity or authorization.
	type contextEntry struct {
		key   string
		value model.OtlpValue
	}
	var context []contextEntry
	complete := true
	attributes.Each(func(key string, value model.OtlpValue) {
		if !complete || isGroupedField(key) || strings.HasPrefix(key, bindPrefix) {
			return
		}
		if value.StringValue != nil {
			if !knownContextString(*value.StringValue) {
				complete = false
				return
			}
		} else if value.IntValue == nil && value.BoolValue == nil && value.DoubleValue == nil {
			complete = false
			return
		}
		context = append(context, contextEntry{key: key, value: value})
	})
	if !complete {
		return "", false
	}
	if len(context) > 1 {
		jskit.SortStable(context, func(left, right contextEntry) int { return jskit.CompareStrings(left.key, right.key) })
	}
	entries := make([][2]any, 0, len(context))
	for _, entry := range context {
		entries = append(entries, [2]any{entry.key, shapeOfValue(entry.value)})
	}
	encoded, err := json.Marshal([]any{entries, [2]string{lookup.kind, lookup.value}})
	if err != nil {
		return "", false
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), true
}

// ObservedCall is ObservedCall.
type ObservedCall struct {
	System  string
	Command string
	IsBatch bool
}

// DuplicateReads is the DuplicateReads class. Group identity is the pointer, as in the TS Set of group objects.
type DuplicateReads struct {
	BlockedTraces *jskit.Set[string]
	Candidates    *jskit.Map[string, *duplicateCandidate]
}

// NewDuplicateReads is the class constructor (the field initialisers).
func NewDuplicateReads() *DuplicateReads {
	return &DuplicateReads{
		BlockedTraces: jskit.NewSet[string](),
		Candidates:    jskit.NewMap[string, *duplicateCandidate](),
	}
}

// Observe is DuplicateReads.observe; ok is false where the TS returns null.
func (reads *DuplicateReads) Observe(traceID string, span model.OtlpObservedSpan, attributes model.OtlpAttributes, call ObservedCall) (fingerprint string, ok bool) {
	if reads.BlockedTraces.Has(traceID) {
		return "", false
	}
	operation := Text(attributes, "db.operation.name", "db.operation")
	redis := call.System == "redis" || call.System == "valkey"
	forbidden := call.IsBatch ||
		attributes.Has("db.operation.batch.size") ||
		attributes.Has("db.transaction.id") ||
		attributes.Has("db.transaction_id") ||
		attributes.Has("transaction.id") ||
		(span.Status != nil && span.Status.Code != nil && *span.Status.Code == 2) ||
		attributes.Has("error.type")
	if !forbidden {
		if redis && slices.Contains(redisReads, call.Command) {
			return "", false
		}
		if call.System == "mongodb" && mongoReadOperation.Test(operation) {
			return "", false
		}
		if (call.System == "aws.dynamodb" || call.System == "dynamodb") && dynamoReadOperation.Test(operation) {
			return "", false
		}
		var lookup *lookupValue
		lookupDefined := false
		if redis && call.Command == "GET" {
			lookup, lookupDefined = redisLookup(attributes), true
		}
		if slices.Contains(sqlSystems, call.System) && (operation == "" || selectOperation.Test(operation)) {
			lookup, lookupDefined = sqlLookup(attributes, call.System)
			if !lookupDefined && explicitTarget(attributes, call.System) && plainSelect(attributes) {
				return "", false
			}
		}
		if lookupDefined && lookup != nil && explicitTarget(attributes, call.System) {
			return identityFingerprint(attributes, lookup)
		}
	}
	// A write with missing target metadata can invalidate any lookup in this trace.
	reads.BlockedTraces.Add(traceID)
	return "", false
}

// Record is DuplicateReads.record.
func (reads *DuplicateReads) Record(fingerprint string, groupKey string, group *model.DuplicateReadGroup, spanID string, span model.OtlpObservedSpan) {
	key := groupKey + fingerprint
	timed := perfmisc.TimedSpan{StartTimeUnixNano: span.StartTimeUnixNano, EndTimeUnixNano: span.EndTimeUnixNano}
	if candidate, found := reads.Candidates.Get(key); found {
		candidate.count++
		candidate.timing.Add(timed)
		return
	}
	timing := perfmisc.NewSpanTiming()
	timing.Add(timed)
	reads.Candidates.Set(key, &duplicateCandidate{group: group, exampleSpanID: spanID, count: 1, timing: timing})
}

// impactObject is the impact of span-timing.ts as the finding carries it: the keys in the order that file lists them.
func impactObject(impact *model.LoopImpact) *rule.Object {
	return rule.NewObject().
		Set("kind", string(impact.Kind)).
		Set("measured", impact.Measured).
		Set("before", impact.Before).
		Set("after", impact.After).
		Set("unit", impact.Unit).
		Set("method", impact.Method)
}

// Results is DuplicateReads.results.
func (reads *DuplicateReads) Results() (findings []*rule.Finding, coveredGroups *jskit.Set[*model.DuplicateReadGroup]) {
	findings = []*rule.Finding{}
	coveredGroups = jskit.NewSet[*model.DuplicateReadGroup]()
	reads.Candidates.Each(func(_ string, candidate *duplicateCandidate) {
		group := candidate.group
		if candidate.count < 2 || reads.BlockedTraces.Has(group.TraceID) {
			return
		}
		finding := rule.EmptyFinding()
		finding.Set("ruleId", "duplicate-key-read").
			Set("traceId", group.TraceID).
			Set("parentSpanId", group.ParentSpanID).
			Set("exampleSpanId", candidate.exampleSpanID).
			Set("count", candidate.count).
			Set("system", group.System).
			Set("message", jskit.NumberToString(float64(candidate.count))+" reads under one parent used the same recorded lookup and identity. Read once into a local `const` (or a per-request cache) and reuse it, unless freshness, ordering or authorization require separate reads.")
		if impact := candidate.timing.Impact(); impact != nil {
			finding.Set("impact", impactObject(impact))
		}
		findings = append(findings, finding)
		if candidate.count == group.Count {
			coveredGroups.Add(group)
		}
	})
	return findings, coveredGroups
}
