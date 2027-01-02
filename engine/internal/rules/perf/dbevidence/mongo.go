// MongoDB checks shared by live catalogs and recorded driver transcripts.
package dbevidence

import (
	"errors"
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const millisecondsPerDay = 86_400_000

func inspectMongoCatalog(document any) ([]*rule.Finding, error) {
	databaseName, named := memberOf(document, "databaseName").(string)
	now, timed := numberOf(memberOf(document, "now"))
	collections, listed := memberOf(document, "collections").([]any)
	operations, profiled := memberOf(document, "operations").([]any)
	if !named || !timed || !listed || !profiled {
		return nil, errors.New("expected MongoDB catalog metadata, collections and operations")
	}
	findings := []*rule.Finding{}
	for _, entry := range collections {
		collection, named := memberOf(entry, "collection").(string)
		specs, indexed := memberOf(entry, "specs").([]any)
		indexStats, measured := memberOf(entry, "indexStats").([]any)
		if !named || !indexed || !measured {
			return nil, errors.New("expected MongoDB collection name, indexes and statistics")
		}
		target := databaseName + "." + collection
		findings = append(findings, unusedIndexFindings(target, collection, indexStats, specs, now)...)
		findings = append(findings, duplicateIndexFindings(target, collection, specs)...)
	}
	return append(findings, collectionScanFindings(databaseName, operations)...), nil
}

// mongoGateway answers the commands inspectMongo sends from a recorded transcript. Concurrent reads may have been
// recorded in any order, so a request takes the first unanswered entry whose command matches it.
type mongoGateway struct {
	databaseName string
	replies      map[mongoRequest]*mongoReply
}

type mongoRequest struct {
	method  string
	command string
}

type mongoReply struct {
	value any
	next  *mongoReply
}

func newMongoGateway(document any) (*mongoGateway, error) {
	object, ok := asRecord(document)
	if !ok {
		return nil, errors.New("expected a recorded MongoDB transcript")
	}
	transcript, _ := memberOf(object, "transcript").([]any)
	gateway := &mongoGateway{
		databaseName: jsString(member(object, "databaseName")),
		replies:      make(map[mongoRequest]*mongoReply, len(transcript)),
	}
	// Build the queues backwards so duplicates replay in order, with one allocation for all replies.
	replies := make([]mongoReply, len(transcript))
	for index := len(transcript) - 1; index >= 0; index-- {
		raw := transcript[index]
		args, _ := memberOf(raw, "args").([]any)
		if len(args) == 0 {
			continue
		}
		request := mongoRequest{method: jsString(member(raw, "method")), command: stringify(args[0])}
		replies[index] = mongoReply{value: decodeInput(memberOf(raw, "response")), next: gateway.replies[request]}
		gateway.replies[request] = &replies[index]
	}
	return gateway, nil
}

func (g *mongoGateway) take(method string, command string) (any, bool) {
	request := mongoRequest{method: method, command: command}
	reply := g.replies[request]
	if reply == nil {
		return nil, false
	}
	g.replies[request] = reply.next
	value := reply.value
	reply.value = nil
	return value, true
}

func (g *mongoGateway) command(document *rule.Object) (any, error) {
	command := jskit.JSONStringify(document)
	if response, ok := g.take("command", command); ok {
		return response, nil
	}
	return nil, rule.Unsupported("the MongoDB transcript has no reply to %s", command)
}

// cursor is gateway.cursor: a native cursor reply, or the single batch of a legacy command reply.
func (g *mongoGateway) cursor(document *rule.Object) ([]any, error) {
	command := jskit.JSONStringify(document)
	if response, ok := g.take("cursor", command); ok {
		items, _ := response.([]any)
		return items, nil
	}
	response, ok := g.take("command", command)
	if !ok {
		return nil, rule.Unsupported("the MongoDB transcript has no reply to %s", command)
	}
	cursor := memberOf(response, "cursor")
	batch, isList := memberOf(cursor, "firstBatch").([]any)
	if !isList {
		return nil, errors.New("Missing MongoDB cursor batch.")
	}
	if id, _ := member(cursor, "id"); jsString(id, true) != "0" {
		return nil, errors.New("Reading more MongoDB results requires a driver with runCursorCommand.")
	}
	return batch, nil
}

type keyEntry struct {
	field     string
	direction any
}

func keyEntries(index any) []keyEntry {
	key, ok := asRecord(memberOf(index, "key"))
	if !ok {
		return nil
	}
	var entries []keyEntry
	key.Each(func(field string, direction any) {
		entries = append(entries, keyEntry{field: field, direction: direction})
	})
	return entries
}

func isPlainKey(index any) bool {
	for _, entry := range keyEntries(index) {
		if direction, ok := numberOf(entry.direction); !ok || (direction != 1 && direction != -1) {
			return false
		}
	}
	return true
}

func isKeyPrefix(shorter any, longer any) bool {
	shorterKeys, longerKeys := keyEntries(shorter), keyEntries(longer)
	if len(shorterKeys) > len(longerKeys) {
		return false
	}
	for position, entry := range shorterKeys {
		other := longerKeys[position]
		if entry.field != other.field || !strictEqual(entry.direction, other.direction) {
			return false
		}
	}
	return true
}

func describeKey(index any) string {
	key, present := member(index, "key")
	if !present {
		return "`undefined`"
	}
	return "`" + stringify(key) + "`"
}

func indexName(index any) string {
	return jsString(member(index, "name"))
}

func isRemovableSpec(index any) bool {
	_, hasExpiry := member(index, "expireAfterSeconds")
	return indexName(index) != "_id_" && !truthy(memberOf(index, "unique")) && !hasExpiry && !truthy(memberOf(index, "partialFilterExpression"))
}

func dropIndexFix(collection string, index any) string {
	return "db.getCollection(" + jskit.JSONStringify(collection) + ").dropIndex(" + stringify(memberOf(index, "name")) + ")"
}

func reportsZeroAccesses(value any) bool {
	switch count := value.(type) {
	case float64:
		return count == 0
	case string:
		return jskit.Trim(count) != "" && jskit.NumberOrNaN(count) == 0
	default:
		return false
	}
}

// Every reporting node must show zero accesses. The youngest counter limits their shared history.
func unusedStatisticsWindow(readings []any, now float64) (*float64, bool) {
	latestStart := math.Inf(-1)
	for _, reading := range readings {
		accesses := memberOf(reading, "accesses")
		if !reportsZeroAccesses(memberOf(accesses, "ops")) {
			return nil, false
		}
		since := memberOf(accesses, "since")
		latestStart = math.Max(latestStart, dateValue(since, since != nil))
	}
	if math.IsNaN(latestStart) || math.IsInf(latestStart, 0) {
		return nil, true
	}
	days := math.Max(0, (now-latestStart)/millisecondsPerDay)
	return &days, true
}

func unusedIndexFindings(target string, collection string, indexStats []any, specs []any, now float64) []*rule.Finding {
	var findings []*rule.Finding
	specByName := map[string]any{}
	for _, candidate := range specs {
		if _, seen := specByName[indexName(candidate)]; !seen {
			specByName[indexName(candidate)] = candidate
		}
	}
	byName := jskit.NewMap[string, []any]()
	for _, stat := range indexStats {
		name := indexName(stat)
		readings, _ := byName.Get(name)
		byName.Set(name, append(readings, stat))
	}
	for _, name := range byName.Keys() {
		spec, ok := specByName[name]
		if !ok || !isRemovableSpec(spec) {
			continue
		}
		readings, _ := byName.Get(name)
		days, unused := unusedStatisticsWindow(readings, now)
		if !unused {
			continue
		}
		scope := "on the node that answered"
		if len(readings) > 1 {
			scope = "across the nodes that answered"
		}
		fix := dropIndexFix(collection, spec)
		finding := rule.EmptyFinding().
			Set("target", target).
			Set("ruleId", "db-unused-index").
			Set("message", "Index `"+indexName(spec)+"` "+describeKey(spec)+" on `"+collection+"` had 0 accesses (measured by $indexStats) "+
				sinceEvent(days, "index statistics began")+
				" "+scope+"; other replica set members keep their own counters. It slows every write. "+
				"If no member uses it, drop it: `"+fix+"`").
			Set("suggestion", fix)
		if days == nil || *days < minimumStatsAgeDays {
			finding.Set("contextualReason", "Index statistics cover less than 7 days; weekly or monthly jobs may still use this index.")
		}
		findings = append(findings, finding)
	}
	return findings
}

// servesQueriesOf: a hidden index serves no query, a sparse one skips documents, and another collation compares
// strings differently.
func servesQueriesOf(longer any, shorter any) bool {
	collation := func(index any) string {
		value := memberOf(index, "collation")
		return stringify(value)
	}
	return !truthy(memberOf(longer, "hidden")) &&
		(!truthy(memberOf(longer, "sparse")) || truthy(memberOf(shorter, "sparse"))) &&
		collation(longer) == collation(shorter)
}

func duplicateIndexFindings(target string, collection string, specs []any) []*rule.Finding {
	var findings []*rule.Finding
	reported := map[string]bool{}
	var plain []any
	for _, spec := range specs {
		if isPlainKey(spec) && !truthy(memberOf(spec, "partialFilterExpression")) {
			plain = append(plain, spec)
		}
	}
	for shorterIndex, shorter := range plain {
		if !isRemovableSpec(shorter) || reported[indexName(shorter)] {
			continue
		}
		var longer any
		for candidateIndex, candidate := range plain {
			if candidateIndex == shorterIndex || !isKeyPrefix(shorter, candidate) || !servesQueriesOf(candidate, shorter) {
				continue
			}
			if len(keyEntries(candidate)) > len(keyEntries(shorter)) || !isRemovableSpec(candidate) ||
				jskit.CompareStrings(indexName(candidate), indexName(shorter)) < 0 {
				longer = candidate
				break
			}
		}
		if longer == nil {
			continue
		}
		reported[indexName(shorter)] = true
		fix := dropIndexFix(collection, shorter)
		findings = append(findings, rule.EmptyFinding().
			Set("target", target).
			Set("ruleId", "db-duplicate-index").
			Set("message", "Index `"+indexName(shorter)+"` "+describeKey(shorter)+" is a prefix of `"+indexName(longer)+"` "+describeKey(longer)+", "+
				"which serves the same queries, so it only slows writes. Drop it: `"+fix+"`").
			Set("suggestion", fix))
	}
	return findings
}

type scanGroup struct {
	namespace          string
	count              float64
	examined, returned profileCounter
}

type profileCounter struct {
	maximum, samples float64
}

func (counter *profileCounter) observe(value any) {
	if text, ok := value.(string); ok && jskit.Trim(text) != "" {
		value = jskit.NumberOrNaN(text)
	}
	measured, err := count(value, "profile counter", false)
	if err != nil {
		return
	}
	counter.samples++
	counter.maximum = math.Max(counter.maximum, measured)
}

func (counter profileCounter) summary(label string) string {
	if counter.samples == 0 {
		return " The profiler did not report " + label + "."
	}
	if counter.samples == 1 {
		return " The only recorded count for " + label + " was " + formatCount(counter.maximum) + "."
	}
	return " The highest recorded count for " + label + " was " + formatCount(counter.maximum) +
		" across " + formatCount(counter.samples) + " measurements."
}

func (group *scanGroup) measurements() string {
	if group.examined.samples == group.count && group.returned.samples == group.count {
		return ", examining up to " + formatCount(group.examined.maximum) + " documents (measured) to return up to " +
			formatCount(group.returned.maximum) + "."
	}
	return "." + group.examined.summary("documents examined") + group.returned.summary("documents returned")
}

func (group *scanGroup) contextualReason() string {
	if group.examined.maximum >= sizeGateRows {
		return ""
	}
	if group.examined.samples < group.count {
		return "Incomplete profiler counts do not establish whether any scan reached the " + formatCount(sizeGateRows) + "-document threshold."
	}
	return "The scans examined at most " + formatCount(group.examined.maximum) + " documents (measured), below the " + formatCount(sizeGateRows) + "-document threshold."
}

func collectionScanFindings(databaseName string, operations []any) []*rule.Finding {
	var groups []*scanGroup
	byNamespace := map[string]*scanGroup{}
	for _, operation := range operations {
		namespace, ok := memberOf(operation, "ns").(string)
		if !ok {
			continue
		}
		group := byNamespace[namespace]
		if group == nil {
			group = &scanGroup{namespace: namespace}
			byNamespace[namespace] = group
			groups = append(groups, group)
		}
		group.count++
		group.examined.observe(memberOf(operation, "docsExamined"))
		group.returned.observe(memberOf(operation, "nreturned"))
	}
	findings := make([]*rule.Finding, 0, len(groups))
	for _, group := range groups {
		target := databaseName + "." + group.namespace
		if strings.HasPrefix(group.namespace, databaseName+".") {
			target = group.namespace
		}
		finding := rule.EmptyFinding().
			Set("target", target).
			Set("ruleId", "mongo-collection-scan-observed").
			Set("message", formatCount(group.count)+" profiled operations on `"+group.namespace+"` scanned the whole collection (COLLSCAN, "+
				"measured by the profiler)"+group.measurements()+" Index the fields those queries filter on, and confirm with "+
				"`explain(\"executionStats\")` and `loadwise perf plan`.")
		if reason := group.contextualReason(); reason != "" {
			finding.Set("contextualReason", reason)
		}
		findings = append(findings, finding)
	}
	return findings
}

func cursorOptions() *rule.Object {
	return rule.NewObject().Set("batchSize", 10_000)
}

func profiledCollectionScans(gateway *mongoGateway) ([]any, error) {
	level, err := gateway.command(rule.NewObject().Set("profile", -1))
	if err != nil {
		return nil, err
	}
	if !(toNumber(member(level, "was")) > 0) {
		return nil, nil
	}
	return gateway.cursor(rule.NewObject().
		Set("find", "system.profile").
		Set("filter", rule.NewObject().Set("planSummary", "COLLSCAN")).
		Set("projection", rule.NewObject().Set("ns", 1).Set("docsExamined", 1).Set("nreturned", 1)).
		Set("sort", rule.NewObject().Set("ts", -1)).
		Set("limit", 200).
		Set("batchSize", 200).
		Set("maxTimeMS", 5000))
}

func statisticsCommand(collection string, stage string, options *rule.Object) *rule.Object {
	return rule.NewObject().
		Set("aggregate", collection).
		Set("pipeline", []any{rule.NewObject().Set(stage, options)}).
		Set("cursor", cursorOptions()).
		Set("maxTimeMS", 5000)
}

// inspectMongo reports unused and duplicate indexes from $indexStats and listIndexes, and the collection scans the
// profiler recorded, when it is on.
func inspectMongo(gateway *mongoGateway, now float64) ([]*rule.Finding, error) {
	if _, err := gateway.command(rule.NewObject().Set("buildInfo", 1)); err != nil {
		return nil, err
	}
	listed, err := gateway.cursor(rule.NewObject().
		Set("listCollections", 1).
		Set("nameOnly", true).
		Set("filter", rule.NewObject().Set("type", "collection")).
		Set("cursor", cursorOptions()))
	if err != nil {
		return nil, err
	}
	var collections []string
	for _, entry := range listed {
		name, ok := memberOf(entry, "name").(string)
		if !ok {
			return nil, rule.Unsupported("a listed MongoDB collection has no string name")
		}
		if !strings.HasPrefix(name, "system.") {
			collections = append(collections, name)
		}
	}
	jskit.SortStable(collections, jskit.CompareStrings)
	findings := []*rule.Finding{}
	for _, collection := range collections {
		target := gateway.databaseName + "." + collection
		if _, err := gateway.cursor(statisticsCommand(collection, "$collStats", rule.NewObject().Set("storageStats", rule.NewObject()))); err != nil {
			return nil, err
		}
		specs, err := gateway.cursor(rule.NewObject().Set("listIndexes", collection).Set("cursor", cursorOptions()))
		if err != nil {
			return nil, err
		}
		indexStats, err := gateway.cursor(statisticsCommand(collection, "$indexStats", rule.NewObject()))
		if err != nil {
			return nil, err
		}
		findings = append(findings, unusedIndexFindings(target, collection, indexStats, specs, now)...)
		findings = append(findings, duplicateIndexFindings(target, collection, specs)...)
	}
	operations, err := profiledCollectionScans(gateway)
	if err != nil {
		return nil, err
	}
	return append(findings, collectionScanFindings(gateway.databaseName, operations)...), nil
}
