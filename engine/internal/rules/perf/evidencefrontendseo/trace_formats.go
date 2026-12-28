// Port of lib/performance/evidence/trace-formats.ts.
package evidencefrontendseo

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

const (
	maxSafeInteger      = float64(1<<53 - 1)
	nanosecondsPerMicro = 1000
	legacyFormatJaeger  = "Jaeger"
	legacyFormatZipkin  = "Zipkin"
)

var (
	legacySpanKinds = map[string]int{
		"internal": 1,
		"server":   2,
		"client":   3,
		"producer": 4,
		"consumer": 5,
	}
	reLegacyTraceID  = jsre.MustCompile(`^(?:[a-f\d]{16}|[a-f\d]{32})$`, "i")
	reLegacySpanID   = jsre.MustCompile(`^[a-f\d]{16}$`, "i")
	reLegacyZeroID   = jsre.MustCompile(`^0+$`, "")
	reLegacyDigits20 = jsre.MustCompile(`^\d{1,20}$`, "")
	reLegacyDigits   = jsre.MustCompile(`^\d+$`, "")
	reLegacyInt      = jsre.MustCompile(`^-?\d+$`, "")
)

func isRecord(value any) (model.OtlpRecord, bool) {
	record, ok := value.(model.OtlpRecord)
	return record, ok && record != nil
}

func isSafeInteger(value any) (int64, bool) {
	switch typed := value.(type) {
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed != math.Trunc(typed) {
			return 0, false
		}
		if typed < -maxSafeInteger || typed > maxSafeInteger {
			return 0, false
		}
		return int64(typed), true
	case int:
		return int64(typed), true
	case int64:
		if float64(typed) < -maxSafeInteger || float64(typed) > maxSafeInteger {
			return 0, false
		}
		return typed, true
	default:
		return 0, false
	}
}

func legacyRecords(value any, field string) ([]model.OtlpRecord, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("Invalid %s array.", field)
	}
	result := make([]model.OtlpRecord, 0, len(list))
	for _, item := range list {
		record, ok := isRecord(item)
		if !ok {
			return nil, fmt.Errorf("Invalid %s array.", field)
		}
		result = append(result, record)
	}
	return result, nil
}

func legacyMicroseconds(value any, present bool, field string) (*big.Int, error) {
	if !present {
		return nil, nil
	}
	if integer, ok := isSafeInteger(value); ok && integer >= 0 {
		return big.NewInt(integer), nil
	}
	if text, ok := value.(string); ok && reLegacyDigits20.Test(text) {
		parsed, _ := new(big.Int).SetString(text, 10)
		return parsed, nil
	}
	return nil, fmt.Errorf("Invalid %s microsecond value.", field)
}

func legacyTiming(span model.OtlpRecord, start *big.Int, duration *big.Int) {
	if start == nil || duration == nil {
		return
	}
	factor := big.NewInt(nanosecondsPerMicro)
	startNano := new(big.Int).Mul(start, factor)
	endNano := new(big.Int).Mul(new(big.Int).Add(start, duration), factor)
	span.Set("startTimeUnixNano", startNano.String())
	span.Set("endTimeUnixNano", endNano.String())
}

func legacyTraceID(value any, format string) (string, error) {
	text, ok := value.(string)
	if !ok || !reLegacyTraceID.Test(text) || reLegacyZeroID.Test(text) {
		return "", fmt.Errorf("Invalid %s trace ID.", format)
	}
	return jskit.PadStart(strings.ToLower(text), 32, "0"), nil
}

func legacySpanID(value any, format string) (string, error) {
	text, ok := value.(string)
	if !ok || !reLegacySpanID.Test(text) || reLegacyZeroID.Test(text) {
		return "", fmt.Errorf("Invalid %s span ID.", format)
	}
	return strings.ToLower(text), nil
}

func legacyKind(value any, present bool, format string) (any, bool, error) {
	if !present {
		return nil, false, nil
	}
	if text, ok := value.(string); ok {
		if code, found := legacySpanKinds[strings.ToLower(text)]; found {
			return float64(code), true, nil
		}
	}
	return nil, false, fmt.Errorf("Invalid %s span kind.", format)
}

func makeTag(key string, valueField string, value any) model.OtlpRecord {
	valObj := jskit.NewMap[string, any]()
	valObj.Set(valueField, value)
	tag := jskit.NewMap[string, any]()
	tag.Set("key", key)
	tag.Set("value", valObj)
	return tag
}

func tagStringValue(tag model.OtlpRecord) (string, bool) {
	val, ok := tag.Get("value")
	if !ok {
		return "", false
	}
	valRecord, ok := isRecord(val)
	if !ok {
		return "", false
	}
	raw, ok := valRecord.Get("stringValue")
	if !ok {
		return "", false
	}
	text, ok := raw.(string)
	return text, ok
}

func tagBoolTrue(tag model.OtlpRecord) bool {
	val, ok := tag.Get("value")
	if !ok {
		return false
	}
	valRecord, ok := isRecord(val)
	if !ok {
		return false
	}
	raw, ok := valRecord.Get("boolValue")
	if !ok {
		return false
	}
	flag, ok := raw.(bool)
	return ok && flag
}

func legacyService(value any, present bool, format string) ([]model.OtlpRecord, error) {
	if !present {
		return []model.OtlpRecord{}, nil
	}
	text, ok := value.(string)
	if !ok {
		return nil, fmt.Errorf("Invalid %s service name.", format)
	}
	if text == "" {
		return []model.OtlpRecord{}, nil
	}
	return []model.OtlpRecord{makeTag("service.name", "stringValue", text)}, nil
}

func jaegerTags(value any, present bool) ([]model.OtlpRecord, error) {
	var raw any = []any{}
	if present && value != nil {
		raw = value
	}
	items, err := legacyRecords(raw, "Jaeger tags")
	if err != nil {
		return nil, err
	}
	tags := make([]model.OtlpRecord, 0, len(items))
	for _, item := range items {
		keyRaw, _ := item.Get("key")
		key, ok := keyRaw.(string)
		if !ok || key == "" {
			return nil, fmt.Errorf("Invalid Jaeger tag key.")
		}
		typeRaw, _ := item.Get("type")
		tagType, _ := typeRaw.(string)
		tagVal, _ := item.Get("value")
		switch tagType {
		case "string":
			if text, ok := tagVal.(string); ok {
				tags = append(tags, makeTag(key, "stringValue", text))
				continue
			}
		case "bool":
			if flag, ok := tagVal.(bool); ok {
				tags = append(tags, makeTag(key, "boolValue", flag))
				continue
			}
		case "int64":
			if _, ok := isSafeInteger(tagVal); ok {
				tags = append(tags, makeTag(key, "intValue", tagVal))
				continue
			}
			if text, ok := tagVal.(string); ok && reLegacyInt.Test(text) {
				tags = append(tags, makeTag(key, "intValue", text))
				continue
			}
		case "float64":
			if num, ok := tagVal.(float64); ok && !math.IsNaN(num) && !math.IsInf(num, 0) {
				tags = append(tags, makeTag(key, "doubleValue", num))
				continue
			}
		case "binary":
			if text, ok := tagVal.(string); ok {
				tags = append(tags, makeTag(key, "bytesValue", text))
				continue
			}
		}
		return nil, fmt.Errorf("Invalid Jaeger tag value.")
	}
	return tags, nil
}

func zipkinTags(value any, present bool) ([]model.OtlpRecord, error) {
	if !present || value == nil {
		return []model.OtlpRecord{}, nil
	}
	record, ok := isRecord(value)
	if !ok {
		return nil, fmt.Errorf("Invalid Zipkin tags object.")
	}
	tags := make([]model.OtlpRecord, 0, record.Len())
	var tagErr error
	record.Each(func(key string, tag any) {
		if tagErr != nil {
			return
		}
		text, ok := tag.(string)
		if key == "" || !ok {
			tagErr = fmt.Errorf("Invalid Zipkin tag value.")
			return
		}
		if key == "db.redis.database_index" && reLegacyDigits.Test(text) {
			if parsed, err := strconv.ParseFloat(text, 64); err == nil {
				if _, safe := isSafeInteger(parsed); safe {
					tags = append(tags, makeTag(key, "intValue", parsed))
					return
				}
			}
		}
		tags = append(tags, makeTag(key, "stringValue", text))
	})
	if tagErr != nil {
		return nil, tagErr
	}
	return tags, nil
}

func jaegerParent(value any, present bool, trace string) (string, bool, error) {
	var raw any = []any{}
	if present && value != nil {
		raw = value
	}
	refs, err := legacyRecords(raw, "Jaeger references")
	if err != nil {
		return "", false, err
	}
	for _, ref := range refs {
		refType, _ := ref.Get("refType")
		if refType != "CHILD_OF" {
			continue
		}
		refTraceRaw, _ := ref.Get("traceID")
		refTrace, err := legacyTraceID(refTraceRaw, legacyFormatJaeger)
		if err != nil {
			return "", false, err
		}
		if refTrace != trace {
			continue
		}
		refSpanRaw, _ := ref.Get("spanID")
		parent, err := legacySpanID(refSpanRaw, legacyFormatJaeger)
		if err != nil {
			return "", false, err
		}
		return parent, true, nil
	}
	return "", false, nil
}

func legacyStatus(attributes []model.OtlpRecord, failed bool) model.OtlpRecord {
	var statusCode string
	for _, tag := range attributes {
		if key, _ := tag.Get("key"); key == "otel.status_code" {
			statusCode, _ = tagStringValue(tag)
			break
		}
	}
	if failed || statusCode == "ERROR" {
		status := jskit.NewMap[string, any]()
		status.Set("code", float64(2))
		return status
	}
	if statusCode == "OK" {
		status := jskit.NewMap[string, any]()
		status.Set("code", float64(1))
		return status
	}
	return nil
}

// The entry of the Jaeger process table a span names, or nil when it names none.
func jaegerProcess(processes any, processID any) (model.OtlpRecord, error) {
	table, ok := isRecord(processes)
	if !ok {
		return nil, nil
	}
	id, ok := processID.(string)
	if !ok {
		return nil, nil
	}
	raw, exists := table.Get(id)
	if !exists {
		return nil, nil
	}
	process, ok := isRecord(raw)
	if !ok {
		return nil, fmt.Errorf("Invalid Jaeger process.")
	}
	return process, nil
}

func jaegerResourceTags(processes any, processID any) ([]model.OtlpRecord, error) {
	process, err := jaegerProcess(processes, processID)
	if err != nil {
		return nil, err
	}
	var serviceName any
	var hasService bool
	var rawTags any
	var hasTags bool
	if process != nil {
		serviceName, hasService = process.Get("serviceName")
		rawTags, hasTags = process.Get("tags")
	}
	tags, err := legacyService(serviceName, hasService, legacyFormatJaeger)
	if err != nil {
		return nil, err
	}
	extra, err := jaegerTags(rawTags, hasTags)
	if err != nil {
		return nil, err
	}
	for _, tag := range extra {
		if key, _ := tag.Get("key"); key != "service.name" {
			tags = append(tags, tag)
		}
	}
	return tags, nil
}

func makeLegacyBatch(resourceTags []model.OtlpRecord) (model.OtlpRecord, *[]any) {
	attrSlice := make([]any, len(resourceTags))
	for i, tag := range resourceTags {
		attrSlice[i] = tag
	}
	resource := jskit.NewMap[string, any]()
	resource.Set("attributes", attrSlice)

	spans := []any{}
	scope := jskit.NewMap[string, any]()
	scope.Set("spans", spans)

	batch := jskit.NewMap[string, any]()
	batch.Set("resource", resource)
	batch.Set("scopeSpans", []any{scope})
	return batch, &spans
}

func finalizeLegacyBatch(batch model.OtlpRecord, spans *[]any) {
	scopeSpans, _ := batch.Get("scopeSpans")
	scope := scopeSpans.([]any)[0].(model.OtlpRecord)
	scope.Set("spans", *spans)
}

type legacyGroupKey struct {
	kind  int // 0=absent, 1=null, 2=string, 3=number, 4=bool, 5=object or array
	str   string
	num   float64
	flag  bool
	other *int
}

func makeLegacyGroupKey(value any, present bool) legacyGroupKey {
	if !present {
		return legacyGroupKey{kind: 0}
	}
	if value == nil {
		return legacyGroupKey{kind: 1}
	}
	switch typed := value.(type) {
	case string:
		return legacyGroupKey{kind: 2, str: typed}
	case float64:
		return legacyGroupKey{kind: 3, num: typed}
	case bool:
		return legacyGroupKey{kind: 4, flag: typed}
	default:
		// Each parsed object or array equals only itself, and an array cannot be hashed.
		return legacyGroupKey{kind: 5, other: new(int)}
	}
}

type legacyGroupEntry struct {
	batch model.OtlpRecord
	spans *[]any
}

// emitGroups hands over the batches of one trace, in the order their groups first appeared.
func emitGroups(groups *jskit.Map[legacyGroupKey, *legacyGroupEntry], emit func(model.OtlpRecord) error) error {
	for _, entry := range groups.Values() {
		finalizeLegacyBatch(entry.batch, entry.spans)
		if err := emit(entry.batch); err != nil {
			return err
		}
	}
	return nil
}

// jaegerTrace is what the spans of one Jaeger trace share.
type jaegerTrace struct {
	id        string
	processes any
}

func addJaegerSpan(span model.OtlpRecord, trace jaegerTrace, groups *jskit.Map[legacyGroupKey, *legacyGroupEntry]) error {
	startRaw, hasStart := span.Get("startTime")
	startMicro, err := legacyMicroseconds(startRaw, hasStart, "Jaeger startTime")
	if err != nil {
		return err
	}
	durRaw, hasDur := span.Get("duration")
	durMicro, err := legacyMicroseconds(durRaw, hasDur, "Jaeger duration")
	if err != nil {
		return err
	}
	if spanTraceRaw, hasSpanTrace := span.Get("traceID"); hasSpanTrace {
		spanTrace, err := legacyTraceID(spanTraceRaw, legacyFormatJaeger)
		if err != nil {
			return err
		}
		if spanTrace != trace.id {
			return fmt.Errorf("Jaeger span trace ID does not match its containing trace.")
		}
	}
	tagsRaw, hasTags := span.Get("tags")
	attributes, err := jaegerTags(tagsRaw, hasTags)
	if err != nil {
		return err
	}
	processIDRaw, hasProcessID := span.Get("processID")
	groupKey := makeLegacyGroupKey(processIDRaw, hasProcessID)
	group, exists := groups.Get(groupKey)
	if !exists {
		resTags, err := jaegerResourceTags(trace.processes, processIDRaw)
		if err != nil {
			return err
		}
		batch, batchSpans := makeLegacyBatch(resTags)
		group = &legacyGroupEntry{batch: batch, spans: batchSpans}
		groups.Set(groupKey, group)
	}
	spanIDRaw, _ := span.Get("spanID")
	sid, err := legacySpanID(spanIDRaw, legacyFormatJaeger)
	if err != nil {
		return err
	}
	refsRaw, hasRefs := span.Get("references")
	parent, hasParent, err := jaegerParent(refsRaw, hasRefs, trace.id)
	if err != nil {
		return err
	}
	var kindAttr any
	var hasKindAttr bool
	for _, tag := range attributes {
		if key, _ := tag.Get("key"); key == "span.kind" {
			if str, ok := tagStringValue(tag); ok {
				kindAttr = str
				hasKindAttr = true
			}
			break
		}
	}
	kindVal, hasKind, err := legacyKind(kindAttr, hasKindAttr, legacyFormatJaeger)
	if err != nil {
		return err
	}
	failed := false
	for _, tag := range attributes {
		if key, _ := tag.Get("key"); key == "error" && tagBoolTrue(tag) {
			failed = true
			break
		}
	}
	status := legacyStatus(attributes, failed)
	filteredAttrs := make([]any, 0, len(attributes))
	for _, tag := range attributes {
		if key, _ := tag.Get("key"); key != "otel.status_code" {
			filteredAttrs = append(filteredAttrs, tag)
		}
	}
	otlpSpan := jskit.NewMap[string, any]()
	otlpSpan.Set("traceId", trace.id)
	otlpSpan.Set("spanId", sid)
	if hasParent {
		otlpSpan.Set("parentSpanId", parent)
	}
	if opName, hasOp := span.Get("operationName"); hasOp {
		otlpSpan.Set("name", opName)
	}
	if hasKind {
		otlpSpan.Set("kind", kindVal)
	}
	if status != nil {
		otlpSpan.Set("status", status)
	}
	otlpSpan.Set("attributes", filteredAttrs)
	legacyTiming(otlpSpan, startMicro, durMicro)
	*group.spans = append(*group.spans, otlpSpan)
	return nil
}

func jaegerBatches(traces []model.OtlpRecord, emit func(model.OtlpRecord) error) error {
	for _, trace := range traces {
		traceIDRaw, _ := trace.Get("traceID")
		normalizedTraceID, err := legacyTraceID(traceIDRaw, legacyFormatJaeger)
		if err != nil {
			return err
		}
		processesRaw, hasProcesses := trace.Get("processes")
		if hasProcesses {
			if _, ok := isRecord(processesRaw); !ok {
				return fmt.Errorf("Invalid Jaeger processes.")
			}
		}
		spansRaw, _ := trace.Get("spans")
		spans, err := legacyRecords(spansRaw, "Jaeger spans")
		if err != nil {
			return err
		}
		groups := jskit.NewMap[legacyGroupKey, *legacyGroupEntry]()
		containing := jaegerTrace{id: normalizedTraceID, processes: processesRaw}
		for _, span := range spans {
			if err := addJaegerSpan(span, containing, groups); err != nil {
				return err
			}
		}
		if err := emitGroups(groups, emit); err != nil {
			return err
		}
	}
	return nil
}

func addZipkinSpan(span model.OtlpRecord, groups *jskit.Map[legacyGroupKey, *legacyGroupEntry]) error {
	localEndpointRaw, hasLocalEndpoint := span.Get("localEndpoint")
	var localEndpoint model.OtlpRecord
	if hasLocalEndpoint && localEndpointRaw != nil {
		rec, ok := isRecord(localEndpointRaw)
		if !ok {
			return fmt.Errorf("Invalid Zipkin local endpoint.")
		}
		localEndpoint = rec
	}
	var serviceName any
	var hasServiceName bool
	if localEndpoint != nil {
		serviceName, hasServiceName = localEndpoint.Get("serviceName")
	}
	groupKey := makeLegacyGroupKey(serviceName, hasServiceName)
	group, exists := groups.Get(groupKey)
	if !exists {
		resTags, err := legacyService(serviceName, hasServiceName, legacyFormatZipkin)
		if err != nil {
			return err
		}
		batch, batchSpans := makeLegacyBatch(resTags)
		group = &legacyGroupEntry{batch: batch, spans: batchSpans}
		groups.Set(groupKey, group)
	}
	tagsRaw, hasTags := span.Get("tags")
	attributes, err := zipkinTags(tagsRaw, hasTags)
	if err != nil {
		return err
	}
	var errorTag string
	hasErrorTag := false
	for _, tag := range attributes {
		if key, _ := tag.Get("key"); key == "error" {
			if str, ok := tagStringValue(tag); ok {
				errorTag = str
				hasErrorTag = true
			}
			break
		}
	}
	traceIDRaw, _ := span.Get("traceId")
	tid, err := legacyTraceID(traceIDRaw, legacyFormatZipkin)
	if err != nil {
		return err
	}
	idRaw, _ := span.Get("id")
	sid, err := legacySpanID(idRaw, legacyFormatZipkin)
	if err != nil {
		return err
	}
	parentRaw, hasParentRaw := span.Get("parentId")
	var parent string
	hasParent := false
	if hasParentRaw && parentRaw != nil {
		parent, err = legacySpanID(parentRaw, legacyFormatZipkin)
		if err != nil {
			return err
		}
		hasParent = true
	}
	kindRaw, hasKindRaw := span.Get("kind")
	kindVal, hasKind, err := legacyKind(kindRaw, hasKindRaw, legacyFormatZipkin)
	if err != nil {
		return err
	}
	status := legacyStatus(attributes, hasErrorTag && errorTag != "false")
	filteredAttrs := make([]any, 0, len(attributes))
	for _, tag := range attributes {
		if key, _ := tag.Get("key"); key != "otel.status_code" && key != "error" {
			filteredAttrs = append(filteredAttrs, tag)
		}
	}
	tsRaw, hasTs := span.Get("timestamp")
	tsMicro, err := legacyMicroseconds(tsRaw, hasTs, "Zipkin timestamp")
	if err != nil {
		return err
	}
	durRaw, hasDur := span.Get("duration")
	durMicro, err := legacyMicroseconds(durRaw, hasDur, "Zipkin duration")
	if err != nil {
		return err
	}
	otlpSpan := jskit.NewMap[string, any]()
	otlpSpan.Set("traceId", tid)
	otlpSpan.Set("spanId", sid)
	if hasParent {
		otlpSpan.Set("parentSpanId", parent)
	}
	if name, hasName := span.Get("name"); hasName {
		otlpSpan.Set("name", name)
	}
	if hasKind {
		otlpSpan.Set("kind", kindVal)
	}
	if status != nil {
		otlpSpan.Set("status", status)
	}
	otlpSpan.Set("attributes", filteredAttrs)
	legacyTiming(otlpSpan, tsMicro, durMicro)
	*group.spans = append(*group.spans, otlpSpan)
	return nil
}

func zipkinBatches(document []any, emit func(model.OtlpRecord) error) error {
	allArrays := true
	for _, item := range document {
		if _, ok := item.([]any); !ok {
			allArrays = false
			break
		}
	}
	var batches []any
	if allArrays {
		batches = document
	} else {
		batches = []any{document}
	}
	for _, input := range batches {
		spans, err := legacyRecords(input, "Zipkin spans")
		if err != nil {
			return err
		}
		groups := jskit.NewMap[legacyGroupKey, *legacyGroupEntry]()
		for _, span := range spans {
			if err := addZipkinSpan(span, groups); err != nil {
				return err
			}
		}
		if err := emitGroups(groups, emit); err != nil {
			return err
		}
	}
	return nil
}

// legacyTraceBatches is legacyTraceBatches(document) of trace-formats.ts. Batches are handed over one trace at a
// time, so an error in a later trace never hides one from inspecting an earlier trace.
// matched is false when document is not a Jaeger or Zipkin export.
func legacyTraceBatches(document any, emit func(model.OtlpRecord) error) (matched bool, err error) {
	if arr, ok := document.([]any); ok {
		return true, zipkinBatches(arr, emit)
	}
	record, ok := isRecord(document)
	if !ok || record.Has("resourceSpans") {
		return false, nil
	}
	if dataRaw, hasData := record.Get("data"); hasData {
		traces, err := legacyRecords(dataRaw, "Jaeger data")
		if err != nil {
			return true, err
		}
		return true, jaegerBatches(traces, emit)
	}
	if record.Has("traceID") {
		return true, jaegerBatches([]model.OtlpRecord{record}, emit)
	}
	return false, nil
}
