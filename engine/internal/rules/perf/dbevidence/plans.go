// Database plan evidence: the findings of an EXPLAIN or explain() document.
package dbevidence

import (
	"errors"
	"math"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const (
	minExamined   = 1_000
	minScanRatio  = 100
	minDiskKiB    = 1_024
	minSkipped    = 10_000
	minPageRatio  = 10
	minSpillBytes = 1_048_576
	minSpills     = 8
	maxSafeNumber = 1<<53 - 1
)

var stageChildKeys = []string{"inputStage", "thenStage", "elseStage", "innerStage", "outerStage", "child", "leftChild", "rightChild"}

const (
	sequentialScanMessage = "This sequential scan read many rows and discarded most of them. Add an index on the filtered columns, for example `CREATE INDEX ON table (column)`, and re-run EXPLAIN to confirm an index scan."
	diskSortMessage       = "This sort spilled to disk because it exceeded work_mem. Add an index matching the ORDER BY so no sort is needed, or reduce the rows sorted; raise `work_mem` only as a last resort."
	deepPageMessage       = "This page walked and discarded many records before returning results, so deeper pages get slower. For sequential navigation use keyset pagination: `WHERE (sort_key, id) > ($1, $2) ORDER BY sort_key, id LIMIT n` instead of a large offset or skip."
	collectionScanMessage = "This collection scan examined many documents to return few. Create an index on the filtered fields, for example `db.collection.createIndex({ field: 1 })`, and re-run explain to confirm IXSCAN."
	mongoSortMessage      = "This sort spilled to disk because it exceeded the in-memory limit. Create an index matching the sort order so no in-memory sort is needed, or filter and project earlier to shrink the input."
)

// PlanInspection is what inspectPlan returns: the engine the document came from and its findings.
type PlanInspection struct {
	Engine   string          `json:"engine"`
	Findings []*rule.Finding `json:"findings"`
}

// count is the nonnegative execution statistic value, or the TypeError a malformed plan raises.
func count(value any, label string, allowFraction bool) (float64, error) {
	number, ok := numberOf(value)
	valid := ok && !math.IsNaN(number) && !math.IsInf(number, 0) && math.Abs(number) <= maxSafeNumber
	if !allowFraction {
		valid = valid && number == math.Trunc(number)
	}
	if !valid || number < 0 {
		return 0, errors.New("Expected a nonnegative numeric execution statistic for " + label + ".")
	}
	return number, nil
}

func children(value any, present bool) ([]any, error) {
	if !present || value == nil {
		return nil, nil
	}
	list, ok := value.([]any)
	if !ok {
		return nil, errors.New("Invalid child plan array.")
	}
	return list, nil
}

func inefficient(examined float64, returned float64) bool {
	return examined >= minExamined && examined >= minScanRatio*math.Max(1, returned)
}

type pageReport struct {
	ruleID, node, path string
	walked, returned   float64
}

func reportPage(findings []*rule.Finding, page pageReport, loops float64) []*rule.Finding {
	skipped := page.walked - page.returned
	if skipped < minSkipped*loops || page.walked < minPageRatio*math.Max(1, page.returned) {
		return findings
	}
	return append(findings, rule.EmptyFinding().
		Set("ruleId", page.ruleID).
		Set("node", page.node).
		Set("path", page.path).
		Set("walked", page.walked).
		Set("returned", page.returned).
		Set("skipped", skipped).
		Set("loops", loops).
		Set("message", deepPageMessage))
}

func diskKiB(sort any, incremental bool) (float64, error) {
	object, ok := asRecord(sort)
	if !ok {
		return 0, errors.New("Invalid PostgreSQL sort statistics.")
	}
	if !incremental {
		if spaceType, _ := object.Get("Sort Space Type"); spaceType != "Disk" {
			return 0, nil
		}
		used, _ := object.Get("Sort Space Used")
		return count(used, "Sort Space Used", false)
	}
	peak := 0.0
	for _, name := range []string{"Full-sort Groups", "Pre-sorted Groups"} {
		group, ok := asRecord(memberOf(object, name))
		if !ok {
			continue
		}
		disk, hasDisk := group.Get("Sort Space Disk")
		if !hasDisk {
			continue
		}
		groups, err := count(memberOf(group, "Group Count"), "Group Count", false)
		if err != nil {
			return 0, err
		}
		if groups > 0 {
			used, err := count(memberOf(disk, "Peak Sort Space Used"), "Peak Sort Space Used", false)
			if err != nil {
				return 0, err
			}
			peak = math.Max(peak, used)
		}
	}
	return peak, nil
}

// peakDiskKiB is the largest disk use of a sort node and its parallel workers.
func peakDiskKiB(node record, incremental bool) (float64, error) {
	maxDisk, err := diskKiB(node, incremental)
	if err != nil {
		return 0, err
	}
	workers, err := children(node.Get("Workers"))
	if err != nil {
		return 0, err
	}
	for _, worker := range workers {
		disk, err := diskKiB(worker, incremental)
		if err != nil {
			return 0, err
		}
		maxDisk = math.Max(maxDisk, disk)
	}
	return maxDisk, nil
}

// limitPlan is a Limit node with its only primary child.
type limitPlan struct {
	child              any
	path               string
	loops, averageRows float64
}

func reportDeepOffset(findings []*rule.Finding, limit limitPlan) ([]*rule.Finding, error) {
	onlyChild, ok := asRecord(limit.child)
	if !ok || !strictEqual(memberOf(onlyChild, "Actual Loops"), limit.loops) {
		return findings, nil
	}
	childAverage, err := count(memberOf(onlyChild, "Actual Rows"), "limit child Actual Rows", true)
	if err != nil {
		return nil, err
	}
	walked, err := count(jskit.Round(childAverage*limit.loops), "limit child total rows", false)
	if err != nil {
		return nil, err
	}
	returned, err := count(jskit.Round(limit.averageRows*limit.loops), "limit total rows", false)
	if err != nil {
		return nil, err
	}
	return reportPage(findings, pageReport{ruleID: "pg-deep-offset", node: "Limit", path: limit.path, walked: walked, returned: returned}, limit.loops), nil
}

// orZero is `value ?? 0`.
func orZero(value any) any {
	if value == nil {
		return 0.0
	}
	return value
}

func solePrimaryChild(plans []any) any {
	primary := -1
	for index, child := range plans {
		relationship, _ := memberOf(child, "Parent Relationship").(string)
		if relationship == "InitPlan" || relationship == "SubPlan" {
			continue
		}
		if primary >= 0 {
			return nil
		}
		primary = index
	}
	if primary < 0 {
		return nil
	}
	return plans[primary]
}

func inspectPostgres(root any) (*PlanInspection, error) {
	type pendingNode struct {
		node any
		path string
	}
	findings := []*rule.Finding{}
	pending := []pendingNode{{node: root, path: "Plan"}}
	for len(pending) > 0 {
		entry := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		node, ok := asRecord(entry.node)
		nodeType, isText := memberOf(node, "Node Type").(string)
		if !ok || !isText {
			return nil, errors.New("Invalid PostgreSQL plan node.")
		}
		loops, err := count(memberOf(node, "Actual Loops"), "Actual Loops (EXPLAIN ANALYZE required)", false)
		if err != nil {
			return nil, err
		}
		averageRows, err := count(memberOf(node, "Actual Rows"), "Actual Rows (EXPLAIN ANALYZE required)", true)
		if err != nil {
			return nil, err
		}
		if loops == 0 {
			continue
		}
		if nodeType == "Seq Scan" {
			removed, err := count(orZero(memberOf(node, "Rows Removed by Filter")), "Rows Removed by Filter", true)
			if err != nil {
				return nil, err
			}
			returned, err := count(jskit.Round(averageRows*loops), "total returned rows", false)
			if err != nil {
				return nil, err
			}
			examined, err := count(returned+jskit.Round(removed*loops), "total examined rows", false)
			if err != nil {
				return nil, err
			}
			if inefficient(examined, returned) {
				findings = append(findings, rule.EmptyFinding().
					Set("ruleId", "pg-sequential-scan").
					Set("node", "Seq Scan").
					Set("path", entry.path).
					Set("examined", examined).
					Set("returned", returned).
					Set("loops", loops).
					Set("message", sequentialScanMessage))
			}
		}
		if nodeType == "Sort" || nodeType == "Incremental Sort" {
			incremental := nodeType == "Incremental Sort"
			maxDisk, err := peakDiskKiB(node, incremental)
			if err != nil {
				return nil, err
			}
			if maxDisk >= minDiskKiB {
				findings = append(findings, rule.EmptyFinding().
					Set("ruleId", "pg-disk-sort").
					Set("node", nodeType).
					Set("path", entry.path).
					Set("maxDiskKiB", maxDisk).
					Set("message", diskSortMessage))
			}
		}
		plans, err := children(node.Get("Plans"))
		if err != nil {
			return nil, err
		}
		if nodeType == "Limit" {
			findings, err = reportDeepOffset(findings, limitPlan{child: solePrimaryChild(plans), path: entry.path, loops: loops, averageRows: averageRows})
			if err != nil {
				return nil, err
			}
		}
		for index := len(plans) - 1; index >= 0; index-- {
			pending = append(pending, pendingNode{node: plans[index], path: entry.path + ".Plans[" + strconv.Itoa(index) + "]"})
		}
	}
	return &PlanInspection{Engine: "postgresql", Findings: findings}, nil
}

type stageEntry struct {
	stage  any
	path   string
	parent record
}

func stageChildren(stage record, path string) ([]stageEntry, error) {
	var result []stageEntry
	for _, key := range stageChildKeys {
		if child, ok := stage.Get(key); ok {
			result = append(result, stageEntry{stage: child, path: path + "." + key})
		}
	}
	inputs, err := children(stage.Get("inputStages"))
	if err != nil {
		return nil, err
	}
	for index, child := range inputs {
		result = append(result, stageEntry{stage: child, path: path + ".inputStages[" + strconv.Itoa(index) + "]"})
	}
	return result, nil
}

func collectionNodes(logicalRoot any) (map[float64]record, error) {
	logical := map[float64]record{}
	if !truthy(logicalRoot) {
		return logical, nil
	}
	pending := []any{logicalRoot}
	for len(pending) > 0 {
		value := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		stage, ok := asRecord(value)
		name, isText := memberOf(stage, "stage").(string)
		if !ok || !isText {
			return nil, errors.New("Invalid MongoDB winning plan.")
		}
		if id, isNumber := numberOf(memberOf(stage, "planNodeId")); name == "COLLSCAN" && isNumber && id == math.Trunc(id) && !math.IsInf(id, 0) {
			logical[id+0] = stage
		}
		nested, err := stageChildren(stage, "")
		if err != nil {
			return nil, err
		}
		for _, child := range nested {
			pending = append(pending, child.stage)
		}
	}
	return logical, nil
}

func reportCollectionScan(findings []*rule.Finding, path string, examined float64, returned float64) []*rule.Finding {
	if !inefficient(examined, returned) {
		return findings
	}
	return append(findings, rule.EmptyFinding().
		Set("ruleId", "mongo-collection-scan").
		Set("node", "COLLSCAN").
		Set("path", path).
		Set("examined", examined).
		Set("returned", returned).
		Set("message", collectionScanMessage))
}

func checkMongoSort(findings []*rule.Finding, stage record, path string) ([]*rule.Finding, error) {
	usedDisk, hasUsedDisk := stage.Get("usedDisk")
	if _, isBool := usedDisk.(bool); hasUsedDisk && !isBool {
		return nil, errors.New("Invalid MongoDB usedDisk statistic.")
	}
	spilledBytes, err := count(orZero(memberOf(stage, "spilledBytes")), "spilledBytes", false)
	if err != nil {
		return nil, err
	}
	spilledStorageBytes, err := count(orZero(memberOf(stage, "spilledDataStorageSize")), "spilledDataStorageSize", false)
	if err != nil {
		return nil, err
	}
	spills, err := count(orZero(memberOf(stage, "spills")), "spills", false)
	if err != nil {
		return nil, err
	}
	if usedDisk == false && (spilledBytes != 0 || spilledStorageBytes != 0 || spills != 0) {
		return nil, errors.New("Inconsistent MongoDB sort spill statistics.")
	}
	if math.Max(spilledBytes, spilledStorageBytes) >= minSpillBytes || spills >= minSpills {
		findings = append(findings, rule.EmptyFinding().
			Set("ruleId", "mongo-disk-sort").
			Set("node", "SORT").
			Set("path", path).
			Set("spills", spills).
			Set("spilledBytes", spilledBytes).
			Set("spilledStorageBytes", spilledStorageBytes).
			Set("message", mongoSortMessage))
	}
	return findings, nil
}

func isMongoSkip(stage record) bool {
	name := memberOf(stage, "stage")
	skip, isNumber := numberOf(memberOf(stage, "skip"))
	return name == "SKIP" || (name == "limitskip" && isNumber && skip > 0)
}

func checkMongoSkip(findings []*rule.Finding, stage record, path string) ([]*rule.Finding, error) {
	input, ok := asRecord(memberOf(stage, "inputStage"))
	if !ok {
		return nil, errors.New("Unsupported MongoDB skip with no executed input stage.")
	}
	walked, err := count(memberOf(input, "nReturned"), "SKIP inputStage.nReturned", false)
	if err != nil {
		return nil, err
	}
	returned, err := count(memberOf(stage, "nReturned"), "SKIP.nReturned", false)
	if err != nil {
		return nil, err
	}
	opensValue := memberOf(stage, "opens")
	if opensValue == nil {
		opensValue = 1.0
	}
	opens, err := count(opensValue, "SKIP opens", false)
	if err != nil {
		return nil, err
	}
	inputOpens, hasInputOpens := input.Get("opens")
	matchingOpens := !hasInputOpens || strictEqual(inputOpens, opens)
	consistentSkip := true
	if memberOf(stage, "stage") == "limitskip" && opens == 1 {
		skip, err := count(memberOf(stage, "skip"), "limitskip skip", false)
		if err != nil {
			return nil, err
		}
		consistentSkip = walked-returned <= skip
	}
	if matchingOpens && consistentSkip {
		findings = reportPage(findings, pageReport{ruleID: "mongo-deep-skip", node: "SKIP", path: path, walked: walked, returned: returned}, opens)
	}
	return findings, nil
}

func checkMongoScan(findings []*rule.Finding, stage record, path string, parent record, logical map[float64]record) ([]*rule.Finding, error) {
	planNodeID := memberOf(stage, "planNodeId")
	var winning record
	if id, isNumber := numberOf(planNodeID); isNumber {
		winning = logical[id+0]
	}
	if winning == nil {
		return nil, errors.New("Unsupported MongoDB slot-based scan without a matching winning COLLSCAN.")
	}
	matchingFilter := parent != nil && memberOf(parent, "stage") == "filter" && strictEqual(memberOf(parent, "planNodeId"), planNodeID)
	if _, hasFilter := winning.Get("filter"); hasFilter && !matchingFilter {
		return nil, errors.New("Unsupported MongoDB slot-based filter layout.")
	}
	if !matchingFilter {
		return findings, nil
	}
	examined, err := count(memberOf(stage, "nReturned"), "scan.nReturned", false)
	if err != nil {
		return nil, err
	}
	returned, err := count(memberOf(parent, "nReturned"), "filter.nReturned", false)
	if err != nil {
		return nil, err
	}
	return reportCollectionScan(findings, path, examined, returned), nil
}

func shardEntries(stage record, path string) ([]stageEntry, error) {
	shards, err := children(stage.Get("shards"))
	if err != nil {
		return nil, err
	}
	entries := make([]stageEntry, 0, len(shards))
	for index, value := range shards {
		shard, ok := asRecord(value)
		if !ok || memberOf(shard, "executionSuccess") == false {
			return nil, errors.New("Invalid or unsuccessful MongoDB shard execution.")
		}
		entries = append(entries, stageEntry{stage: memberOf(shard, "executionStages"), path: path + ".shards[" + strconv.Itoa(index) + "].executionStages"})
	}
	return entries, nil
}

func inspectMongoPlan(document record) (*PlanInspection, error) {
	stats, ok := asRecord(memberOf(document, "executionStats"))
	if !ok {
		return nil, errors.New("MongoDB executionStats with executed stages is required.")
	}
	if _, ok := asRecord(memberOf(stats, "executionStages")); !ok {
		return nil, errors.New("MongoDB executionStats with executed stages is required.")
	}
	if memberOf(stats, "executionSuccess") == false {
		return nil, errors.New("MongoDB reports an unsuccessful execution.")
	}
	if _, err := count(memberOf(stats, "nReturned"), "executionStats.nReturned", false); err != nil {
		return nil, err
	}
	if _, err := count(memberOf(stats, "totalDocsExamined"), "executionStats.totalDocsExamined", false); err != nil {
		return nil, err
	}
	logical, err := collectionNodes(memberOf(memberOf(memberOf(document, "queryPlanner"), "winningPlan"), "queryPlan"))
	if err != nil {
		return nil, err
	}
	findings := []*rule.Finding{}
	pending := []stageEntry{{stage: memberOf(stats, "executionStages"), path: "executionStats.executionStages"}}
	for len(pending) > 0 {
		entry := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		stage, ok := asRecord(entry.stage)
		name, isText := memberOf(stage, "stage").(string)
		if !ok || !isText {
			return nil, errors.New("Invalid MongoDB execution stage.")
		}
		if opens, isNumber := numberOf(memberOf(stage, "opens")); isNumber && opens == 0 {
			continue
		}
		if name == "SORT" || name == "sort" {
			if findings, err = checkMongoSort(findings, stage, entry.path); err != nil {
				return nil, err
			}
		}
		if isMongoSkip(stage) {
			if findings, err = checkMongoSkip(findings, stage, entry.path); err != nil {
				return nil, err
			}
		}
		switch name {
		case "COLLSCAN":
			examined, err := count(memberOf(stage, "docsExamined"), "docsExamined", false)
			if err != nil {
				return nil, err
			}
			returned, err := count(memberOf(stage, "nReturned"), "nReturned", false)
			if err != nil {
				return nil, err
			}
			findings = reportCollectionScan(findings, entry.path, examined, returned)
		case "scan":
			if findings, err = checkMongoScan(findings, stage, entry.path, entry.parent, logical); err != nil {
				return nil, err
			}
		}
		nested, err := stageChildren(stage, entry.path)
		if err != nil {
			return nil, err
		}
		shards, err := shardEntries(stage, entry.path)
		if err != nil {
			return nil, err
		}
		nested = append(nested, shards...)
		for index := len(nested) - 1; index >= 0; index-- {
			child := nested[index]
			child.parent = stage
			pending = append(pending, child)
		}
	}
	return &PlanInspection{Engine: "mongodb", Findings: findings}, nil
}

// InspectPlan reads a PostgreSQL EXPLAIN (ANALYZE, FORMAT JSON) document or a MongoDB explain("executionStats")
// document and reports scans, sorts and pages that did far more work than their result needed.
func InspectPlan(document any) (*PlanInspection, error) {
	if list, ok := document.([]any); ok && len(list) == 1 {
		if plan, ok := asRecord(memberOf(list[0], "Plan")); ok {
			return inspectPostgres(plan)
		}
	}
	if plan, ok := asRecord(memberOf(document, "Plan")); ok {
		return inspectPostgres(plan)
	}
	if object, ok := asRecord(document); ok {
		_, hasStats := object.Get("executionStats")
		_, hasPlanner := object.Get("queryPlanner")
		if hasStats || hasPlanner {
			return inspectMongoPlan(object)
		}
	}
	return nil, errors.New(`Expected PostgreSQL EXPLAIN (ANALYZE, FORMAT JSON) or MongoDB explain("executionStats") with a query-stage tree.`)
}
