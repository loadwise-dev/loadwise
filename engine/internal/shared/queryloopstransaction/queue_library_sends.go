// Port of lib/performance/query-loops/queue-library-sends.ts.
package queryloopstransaction

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var beeQueuePackages = []string{"bee-queue", "@types/bee-queue"}
var pgBossPackages = []string{"pg-boss"}
var sqsPackages = []string{"@aws-sdk/client-sqs"}

const kafkajsModule = "kafkajs/"

// Keys that pin a message to one ordered stream, so the loop may be keeping a deliberate order.
var sqsOrderingKeys = map[string]bool{"MessageGroupId": true}
var kafkaOrderingKeys = map[string]bool{"key": true, "partition": true}

// LibrarySendInfoUnit is the unit a queue library enqueues per call.
type LibrarySendInfoUnit string

const (
	LibrarySendInfoUnitJob     LibrarySendInfoUnit = "job"
	LibrarySendInfoUnitMessage LibrarySendInfoUnit = "message"
)

// LibrarySendInfo is the LibrarySend interface of the TS (renamed: the function of that name takes the Go name): one job or message enqueued by a queue library other than BullMQ, with the call that batches it.
type LibrarySendInfo struct {
	Library   string
	Unit      LibrarySendInfoUnit
	RoundTrip string
	Batch     string
	// ContextualReason is optional in the TS; "" means absent.
	ContextualReason string
}

var beeQueue = LibrarySendInfo{
	Library:   "bee-queue",
	Unit:      LibrarySendInfoUnitJob,
	RoundTrip: "its own Redis round trip",
	Batch:     "`queue.saveAll(jobs)`",
}

var pgBoss = LibrarySendInfo{
	Library:   "pg-boss",
	Unit:      LibrarySendInfoUnitJob,
	RoundTrip: "its own database insert",
	Batch:     "`boss.insert(name, jobs)` (pg-boss 10 and later; `boss.insert(jobs)` before 10)",
}

var sqs = LibrarySendInfo{
	Library:   "SQS",
	Unit:      LibrarySendInfoUnitMessage,
	RoundTrip: "its own HTTPS request",
	Batch:     "`SendMessageBatchCommand` (up to 10 messages per call)",
}

var kafkajs = LibrarySendInfo{
	Library:   "kafkajs",
	Unit:      LibrarySendInfoUnitMessage,
	RoundTrip: "its own produce request to the broker",
	Batch:     "one `send` with all the messages in `messages`, or `producer.sendBatch`",
}

const sqsOrderingReason = "The message has a `MessageGroupId`, or its input is not visible: a FIFO queue keeps order per group, and a loop may be sending one message at a time on purpose. `SendMessageBatchCommand` keeps the order of messages within one batch."
const kafkaOrderingReason = "The message has a `key` or `partition`, or its shape is not visible: per-key order may be why the loop sends one message at a time. One `send` keeps the order of the messages it carries."

// packageTypeCheckerKey holds the context's isPackageType, which the TypeScript creates once per rule context.
var packageTypeCheckerKey = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("queryloopstransaction.packageTypeChecker")

// isPackageType is `context.isPackageType(node, packages, typeNames)`.
// TODO(F-scan-program): the foundation should expose isPackageType on the rule context.
func isPackageType(context *rule.Context, node *ast.Node, packages []string, typeNames []string) bool {
	create := func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	}
	if context.Program == nil {
		return create()(node, packages, typeNames)
	}
	return packageTypeCheckerKey.InProgram(context.Program, create)(node, packages, typeNames)
}

// lacksKeys: `object` is a literal whose own keys are all visible and none is in `keys`. A quoted key counts
// by its value; a spread or a dynamic computed key makes the keys unknown. A nil object is undefined.
func lacksKeys(object *ast.Node, keys map[string]bool) bool {
	if object == nil {
		return false
	}
	literal := skipOuterExpressions(object)
	if !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	for _, property := range literal.Properties() {
		if ast.IsSpreadAssignment(property) {
			return false
		}
		name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !ok || keys[name] {
			return false
		}
	}
	return true
}

// `queue.createJob(data).save()` or `job.save()` on a bee-queue Job.
func beeQueueSend(callee *ast.Node, context *rule.Context) *LibrarySendInfo {
	if callee.Name().Text() != "save" {
		return nil
	}
	if isPackageType(context, expressionOf(callee), beeQueuePackages, []string{"Job"}) {
		send := beeQueue
		return &send
	}
	return nil
}

func pgBossSend(callee *ast.Node, context *rule.Context) *LibrarySendInfo {
	if callee.Name().Text() != "send" {
		return nil
	}
	if isPackageType(context, expressionOf(callee), pgBossPackages, []string{"PgBoss"}) {
		send := pgBoss
		return &send
	}
	return nil
}

// sqsInput is SDK v3: `client.send(new SendMessageCommand(input))` on an SQSClient, or `sqs.sendMessage(input)`
// on the aggregated SQS client. ok is false where TypeScript returns undefined; argument may be nil (undefined).
func sqsInput(call *ast.Node, callee *ast.Node, context *rule.Context) (argument *ast.Node, ok bool) {
	arguments := astkit.Arguments(call)
	if len(arguments) == 0 {
		return nil, false
	}
	first := arguments[0]
	name := callee.Name().Text()
	if name == "sendMessage" && isPackageType(context, expressionOf(callee), sqsPackages, []string{"SQS"}) {
		return first, true
	}
	if name != "send" || !isPackageType(context, expressionOf(callee), sqsPackages, []string{"SQSClient"}) {
		return nil, false
	}
	if !isPackageType(context, first, sqsPackages, []string{"SendMessageCommand"}) {
		return nil, false
	}
	command := skipOuterExpressions(first)
	if ast.IsNewExpression(command) {
		commandArguments := astkit.Arguments(command)
		if len(commandArguments) > 0 {
			return commandArguments[0], true
		}
	}
	return nil, true
}

func sqsSend(call *ast.Node, callee *ast.Node, context *rule.Context) *LibrarySendInfo {
	argument, ok := sqsInput(call, callee, context)
	if !ok {
		return nil
	}
	send := sqs
	if !lacksKeys(argument, sqsOrderingKeys) {
		send.ContextualReason = sqsOrderingReason
	}
	return &send
}

// kafkaSend is `producer.send({ topic, messages: [message] })`: a one-message array literal built per item. A
// `messages` collection built elsewhere is a chunk, and a literal of several messages is already a
// batch. A spread could replace `messages`, so a record with one is skipped.
func kafkaSend(call *ast.Node, callee *ast.Node, context *rule.Context) *LibrarySendInfo {
	if callee.Name().Text() != "send" {
		return nil
	}
	declaration := astkit.ResolvedDeclaration(call, context.Checker)
	if declaration == nil {
		return nil
	}
	if modulePath, ok := coresyntaxast.ModulePathOf(declaration); !ok || !strings.HasPrefix(modulePath, kafkajsModule) {
		return nil
	}
	arguments := astkit.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	record := skipOuterExpressions(arguments[0])
	if !ast.IsObjectLiteralExpression(record) {
		return nil
	}
	for _, property := range record.Properties() {
		if ast.IsSpreadAssignment(property) {
			return nil
		}
	}
	var messages *ast.Node
	for _, property := range record.Properties() {
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		if name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); ok && name == "messages" {
			messages = property
			break
		}
	}
	if messages == nil {
		return nil
	}
	list := skipOuterExpressions(tsx.Unreparse(messages.Initializer()))
	if !ast.IsArrayLiteralExpression(list) || len(list.Elements()) != 1 {
		return nil
	}
	message := list.Elements()[0]
	if ast.IsSpreadElement(message) {
		return nil
	}
	send := kafkajs
	if !lacksKeys(message, kafkaOrderingKeys) {
		send.ContextualReason = kafkaOrderingReason
	}
	return &send
}

// LibrarySend is librarySend of queue-library-sends.ts (nil when undefined): the library a per-item send belongs to,
// when it is bee-queue, pg-boss, SQS v3 or kafkajs.
func LibrarySend(call *ast.Node, context *rule.Context) *LibrarySendInfo {
	callee := expressionOf(call)
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	if send := beeQueueSend(callee, context); send != nil {
		return send
	}
	if send := pgBossSend(callee, context); send != nil {
		return send
	}
	if send := sqsSend(call, callee, context); send != nil {
		return send
	}
	return kafkaSend(call, callee, context)
}

// LibrarySendMessage is librarySendMessage of queue-library-sends.ts.
func LibrarySendMessage(send *LibrarySendInfo, callee *ast.Node) string {
	unit := string(send.Unit)
	return "`" + nodeText(callee) + "()` sends one " + send.Library + " " + unit + " per item, and each call is " + send.RoundTrip + ". Collect the " + unit + "s and send them with " + send.Batch + ". Ignore if a later " + unit + " needs the earlier one's result or id."
}
