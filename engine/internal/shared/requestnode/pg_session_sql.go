// Port of lib/performance/datastores/pg-session-sql.ts.
package requestnode

import (
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

// SavepointSubscriptions is one entry of SessionEffects.savepoints.
type SavepointSubscriptions struct {
	Name          string
	Subscriptions *jskit.Set[string]
}

// SessionEffects is the SessionEffects interface.
type SessionEffects struct {
	AdvisoryLocks *jskit.Map[string, int]
	Subscriptions *jskit.Set[string]
	// PendingSubscriptions is nil when undefined.
	PendingSubscriptions *jskit.Set[string]
	Savepoints           []SavepointSubscriptions
}

// SessionSqlCandidate is sessionSqlCandidate.
var SessionSqlCandidate = jsre.MustCompile(`\b(?:listen|unlisten|discard|pg_(?:try_)?advisory_)`, "i")
var transactionCandidate = jsre.MustCompile(`\b(?:begin|start\s+transaction|commit|rollback|abort|end|savepoint|release)\b`, "i")
var integerText = jsre.MustCompile(`^-?\d+$`, "")

var advisoryAcquire = jskit.NewSet(
	"pg_advisory_lock",
	"pg_advisory_lock_shared",
	"pg_try_advisory_lock",
	"pg_try_advisory_lock_shared",
)
var advisoryRelease = jskit.NewSet("pg_advisory_unlock", "pg_advisory_unlock_shared")

// NewSessionEffects is newSessionEffects.
func NewSessionEffects() SessionEffects {
	return SessionEffects{AdvisoryLocks: jskit.NewMap[string, int](), Subscriptions: jskit.NewSet[string]()}
}

// The nodes the parser produces are JSON objects: each helper reads one member and gives the zero value of the
// missing case, as TypeScript's optional chaining does.

func object(value any) map[string]any {
	node, _ := value.(map[string]any)
	return node
}

func objects(value any) []map[string]any {
	items, _ := value.([]any)
	nodes := make([]map[string]any, len(items))
	for index, item := range items {
		nodes[index] = object(item)
	}
	return nodes
}

func stringMember(value any) string {
	known, _ := value.(string)
	return known
}

// truthy is JavaScript truthiness of a parsed JSON value.
func truthy(value any) bool {
	switch known := value.(type) {
	case nil:
		return false
	case bool:
		return known
	case float64:
		return known != 0 && !math.IsNaN(known)
	case int:
		return known != 0
	case string:
		return known != ""
	}
	return true
}

func knownLockKey(args []map[string]any) (string, bool) {
	numbers := make([]string, 0, len(args))
	for _, argument := range args {
		constant := object(argument["A_Const"])
		if integer := object(constant["ival"]); integer != nil {
			value, _ := integer["ival"].(float64)
			numbers = append(numbers, jskit.NumberToString(value))
			continue
		}
		bigInteger := stringMember(object(constant["fval"])["fval"])
		if bigInteger == "" || !integerText.Test(bigInteger) {
			return "", false
		}
		numbers = append(numbers, bigInteger)
	}
	if len(numbers) == 0 {
		return "", false
	}
	return strings.Join(numbers, ","), true
}

func decrementLock(locks *jskit.Map[string, int], exactKey string, kind string) {
	var candidates []string
	for _, held := range locks.Keys() {
		if held == exactKey || held == kind || (exactKey == kind && strings.HasPrefix(held, kind)) {
			candidates = append(candidates, held)
		}
	}
	// An ambiguous unlock can discharge any matching entry. Keep the remaining count while
	// deferring which specific key remains, so a later literal unlock can still match it.
	if len(candidates) > 1 {
		remaining := -1
		for _, candidate := range candidates {
			held, _ := locks.Get(candidate)
			remaining += held
			locks.Delete(candidate)
		}
		if remaining > 0 {
			locks.Set(kind, remaining)
		}
		return
	}
	if len(candidates) == 0 {
		return
	}
	key := candidates[0]
	count, _ := locks.Get(key)
	if count > 1 {
		locks.Set(key, count-1)
	} else {
		locks.Delete(key)
	}
}

func clearSet(set *jskit.Set[string]) {
	for _, value := range set.Values() {
		set.Delete(value)
	}
}

func clearLocks(locks *jskit.Map[string, int]) {
	for _, key := range locks.Keys() {
		locks.Delete(key)
	}
}

func applyAdvisoryEffect(node map[string]any, effects *SessionEffects) {
	value := object(object(node["ResTarget"])["val"])
	for value != nil && object(value["TypeCast"]) != nil {
		value = object(object(value["TypeCast"])["arg"])
	}
	call := object(value["FuncCall"])
	names := objects(call["funcname"])
	if len(names) > 2 || (len(names) == 2 && stringMember(object(names[0]["String"])["sval"]) != "pg_catalog") {
		return
	}
	if len(names) == 0 {
		return
	}
	name := stringMember(object(names[len(names)-1]["String"])["sval"])
	if name == "" {
		return
	}
	kind := "exclusive:"
	if strings.HasSuffix(name, "_shared") {
		kind = "shared:"
	}
	lockKey, _ := knownLockKey(objects(call["args"]))
	key := kind + lockKey
	locks := effects.AdvisoryLocks
	if advisoryAcquire.Has(name) {
		held, _ := locks.Get(key)
		locks.Set(key, held+1)
	} else if advisoryRelease.Has(name) {
		decrementLock(locks, key, kind)
	} else if name == "pg_advisory_unlock_all" {
		clearLocks(locks)
	}
}

func updateSubscriptionSavepoints(transaction map[string]any, effects *SessionEffects) {
	name := stringMember(transaction["savepoint_name"])
	if name == "" || effects.PendingSubscriptions == nil {
		return
	}
	kind := stringMember(transaction["kind"])
	if kind == "TRANS_STMT_SAVEPOINT" {
		effects.Savepoints = append(effects.Savepoints, SavepointSubscriptions{
			Name:          name,
			Subscriptions: jskit.NewSet(effects.PendingSubscriptions.Values()...),
		})
		return
	}
	position := -1
	for index := len(effects.Savepoints) - 1; index >= 0; index-- {
		if effects.Savepoints[index].Name == name {
			position = index
			break
		}
	}
	if position < 0 {
		return
	}
	if kind == "TRANS_STMT_ROLLBACK_TO" {
		effects.PendingSubscriptions = jskit.NewSet(effects.Savepoints[position].Subscriptions.Values()...)
		effects.Savepoints = effects.Savepoints[:position+1]
	} else if kind == "TRANS_STMT_RELEASE" {
		effects.Savepoints = effects.Savepoints[:position]
	}
}

func applySubscriptionEffect(node map[string]any, effects *SessionEffects) {
	transaction := object(node["TransactionStmt"])
	kind := stringMember(transaction["kind"])
	if kind == "TRANS_STMT_BEGIN" || kind == "TRANS_STMT_START" {
		if effects.PendingSubscriptions == nil {
			effects.PendingSubscriptions = jskit.NewSet(effects.Subscriptions.Values()...)
		}
	}
	if kind == "TRANS_STMT_COMMIT" || kind == "TRANS_STMT_ROLLBACK" {
		if kind == "TRANS_STMT_COMMIT" && effects.PendingSubscriptions != nil {
			effects.Subscriptions = effects.PendingSubscriptions
		}
		if truthy(transaction["chain"]) {
			effects.PendingSubscriptions = jskit.NewSet(effects.Subscriptions.Values()...)
		} else {
			effects.PendingSubscriptions = nil
		}
		effects.Savepoints = effects.Savepoints[:0]
	}
	if transaction != nil {
		updateSubscriptionSavepoints(transaction, effects)
	}
	subscriptions := effects.PendingSubscriptions
	if subscriptions == nil {
		subscriptions = effects.Subscriptions
	}
	if added := stringMember(object(node["ListenStmt"])["conditionname"]); added != "" {
		subscriptions.Add(added)
	}
	if unlisten := object(node["UnlistenStmt"]); unlisten != nil {
		if removed := stringMember(unlisten["conditionname"]); removed != "" {
			subscriptions.Delete(removed)
		} else {
			clearSet(subscriptions)
		}
	}
}

func applyNode(node map[string]any, effects *SessionEffects) {
	applySubscriptionEffect(node, effects)
	if stringMember(object(node["DiscardStmt"])["target"]) == "DISCARD_ALL" && effects.PendingSubscriptions == nil {
		clearSet(effects.Subscriptions)
		clearLocks(effects.AdvisoryLocks)
	}
	selection := object(node["SelectStmt"])
	filter := object(selection["whereClause"])
	limit := object(selection["limitCount"])
	condition := object(filter["A_Const"])
	if truthy(condition["isnull"]) {
		return
	}
	if boolean := object(condition["boolval"]); boolean != nil && !truthy(boolean["boolval"]) {
		return
	}
	if integer := object(object(limit["A_Const"])["ival"]); integer != nil && !truthy(integer["ival"]) {
		return
	}
	for _, target := range objects(selection["targetList"]) {
		applyAdvisoryEffect(target, effects)
	}
}

// RecordSessionEffects is recordSessionEffects: the main scanner initializes the parser before scanning source files.
// Callers that skip that preparation cannot establish a session effect for SQL that needs parsing.
func RecordSessionEffects(sqlParser bool, text string, effects *SessionEffects) (recorded bool) {
	if !SessionSqlCandidate.Test(text) && !transactionCandidate.Test(text) {
		return true
	}
	// The TypeScript's try/catch: a throw from the parser or the walk means the effects are unknown.
	defer func() {
		if failure := recover(); failure != nil {
			if _, notPorted := failure.(rule.NotPortedError); notPorted {
				panic(failure)
			}
			recorded = false
		}
	}()
	statements := sql.ParseStatementsFor(sqlParser, text)
	for _, statement := range statements {
		if statement.Error != nil {
			return false
		}
	}
	for _, statement := range statements {
		if statement.Node != nil {
			applyNode(statement.Node, effects)
		}
	}
	return true
}
