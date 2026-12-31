package queryloopsguard

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const notificationLoopsRuleID = "notification-send-in-loop"
const expoSDK = "expo-server-sdk"

var twilioMessageFile = jsre.MustCompile(`^twilio\/.*\/message\.d\.ts$`, "")
var snsClientFile = jsre.MustCompile(`^aws-sdk\/clients\/sns\.d\.ts$`, "")
var sesClientFile = jsre.MustCompile(`^aws-sdk\/clients\/ses\.d\.ts$`, "")

// Only project functions named like a sender are searched for a wrapped provider call, which keeps
// the scan of every call inside a loop cheap.
var wrapperName = jsre.MustCompile("send|notif|push|mail|publish|message", "i")

const personalisationNote = "If each recipient needs different content, build one message per recipient and send them in a single batch call: batch APIs take a per-message payload."

// Provider is a notification provider whose per-item sends have a batch alternative.
type Provider struct {
	Label string
	// Packages are the module path prefixes the provider's declarations live under.
	Packages []string
	Methods  *jskit.Set[string]
	// Owners is the class or interface that must declare the method, when the package reuses its name elsewhere; nil
	// when undefined.
	Owners *jskit.Set[string]
	// Commands are the AWS command classes passed to the generic `send` of SDK v3; nil when undefined.
	Commands *jskit.Set[string]
	// ClientFile is the AWS SDK v2 file that declares the service client; nil when undefined.
	ClientFile *jsre.Regexp
	// File is nil when undefined.
	File  *jsre.Regexp
	Batch string
	// Level is 'default' or 'contextual'.
	Level string
	// ContextualReason is why a contextual provider's loop may be fine, when the generic reason does not fit; "" when
	// undefined.
	ContextualReason string
}

// A project helper that makes one provider call per invocation.
type wrappedSend struct {
	call     *ast.Node
	provider *Provider
}

var providersKey = rule.NewKey[map[string][]*Provider]("R-perf-query-loops-guard.providers")

var (
	providerImportsKey = rule.NewKey[[]string]("R-perf-query-loops-guard.providerImports")
	providerFilesKey   = rule.NewKey[map[*ast.SourceFile]bool]("R-perf-query-loops-guard.providerFiles")
)

// The module names of the providers, as an import or require writes them.
func providerImports() []string {
	var modules []string
	for _, provider := range providers() {
		for _, directory := range provider.Packages {
			module := strings.TrimSuffix(strings.TrimPrefix(directory, "@types/"), "/")
			if !slices.Contains(modules, module) {
				modules = append(modules, module)
			}
		}
	}
	return modules
}

// Only a file that imports a provider can rename one of its sends.
func importsProvider(file *ast.SourceFile, context *model.PerformanceRuleContext) bool {
	files := providerFilesKey.InProgram(context.Program, func() map[*ast.SourceFile]bool { return make(map[*ast.SourceFile]bool) })
	imports, known := files[file]
	if !known {
		imports = slices.ContainsFunc(providerImportsKey.InProgram(context.Program, providerImports), func(module string) bool {
			return strings.Contains(file.Text(), module)
		})
		files[file] = imports
	}
	return imports
}

// Several SDKs share method names. Preserve the declaration order for each name.
func providersByMethod() map[string][]*Provider {
	all := providers()
	byMethod := make(map[string][]*Provider)
	for i := range all {
		for method := range all[i].Methods.All {
			byMethod[method] = append(byMethod[method], &all[i])
		}
	}
	return byMethod
}

// `level` is 'default' when the provider documents a batch call that fits the loop, and
// 'contextual' when the batch shape depends on whether the content is identical or the provider
// only offers connection reuse.
func providers() []Provider {
	awsPackages := []string{"@aws-sdk/", "@smithy/", "aws-sdk/"}
	return append([]Provider{
		{
			Label:    "firebase-admin messaging",
			Packages: []string{"firebase-admin/"},
			Methods:  jskit.NewSet("send", "sendToDevice"),
			Batch:    "`messaging().sendEach(messages)` (up to 500 per call) or `sendEachForMulticast({ tokens, ... })`",
			Level:    "default",
		},
		{
			Label:    "@sendgrid/mail",
			Packages: []string{"@sendgrid/mail/"},
			Methods:  jskit.NewSet("send"),
			Batch:    "`sgMail.send(messages)` with an array, or one message with `personalizations`",
			Level:    "default",
		},
		{
			Label:    expoSDK,
			Packages: []string{expoSDK + "/"},
			Methods:  jskit.NewSet("sendPushNotificationsAsync"),
			Batch:    "`expo.chunkPushNotifications(messages)` and one `sendPushNotificationsAsync(chunk)` per chunk of 100",
			Level:    "default",
		},
		{
			Label:    "OneSignal",
			Packages: []string{"onesignal-node/", "@onesignal/node-onesignal/"},
			Methods:  jskit.NewSet("createNotification"),
			Batch:    "one notification that targets a list of recipients (`include_player_ids` or `include_subscription_ids`)",
			Level:    "default",
		},
		{
			Label:      "AWS SNS publish",
			Packages:   awsPackages,
			Methods:    jskit.NewSet("send", "publish"),
			Commands:   jskit.NewSet("PublishCommand"),
			ClientFile: snsClientFile,
			Batch:      "`PublishBatchCommand` (up to 10 messages per call)",
			Level:      "default",
		},
		{
			Label:      "AWS SES send",
			Packages:   awsPackages,
			Methods:    jskit.NewSet("send", "sendEmail", "sendTemplatedEmail"),
			Commands:   jskit.NewSet("SendEmailCommand", "SendTemplatedEmailCommand"),
			ClientFile: sesClientFile,
			Batch:      "`SendBulkEmailCommand` / `sendBulkTemplatedEmail` (up to 50 destinations per call), or one message with several recipients when the content is identical",
			Level:      "contextual",
		},
		{
			Label:    "nodemailer sendMail",
			Packages: []string{"nodemailer/", "@types/nodemailer/"},
			Methods:  jskit.NewSet("sendMail"),
			Batch:    "one message with several recipients when the content is identical, or a pooled transport (`pool: true`) so the SMTP connection is reused",
			Level:    "contextual",
		},
		{
			Label:    "web-push sendNotification",
			Packages: []string{"web-push/", "@types/web-push/"},
			Methods:  jskit.NewSet("sendNotification"),
			Batch:    "no batch call exists; send the payload to the subscriptions with bounded concurrency instead of one at a time",
			Level:    "contextual",
		},
		{
			Label:    "Twilio messages.create",
			Packages: []string{"twilio/"},
			Methods:  jskit.NewSet("create"),
			File:     twilioMessageFile,
			Batch:    "the Twilio Notify API (one request with a list of bindings), or bounded concurrency",
			Level:    "contextual",
		},
	}, emailAPIProviders()...)
}

func calledName(callee *ast.Node) string {
	callee = ast.SkipOuterExpressions(tsx.Unreparse(callee), ast.OEKAll)
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	name, _ := coresyntaxast.StaticMemberName(callee)
	return name
}

func ownerName(declaration *ast.Node) string {
	owner := tsx.Parent(declaration)
	if (ast.IsClassDeclaration(owner) || ast.IsInterfaceDeclaration(owner)) && owner.Name() != nil {
		return owner.Name().Text()
	}
	return ""
}

func argumentTypeName(call *ast.Node, context *model.PerformanceRuleContext) string {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return ""
	}
	symbol := context.Checker.GetTypeAtLocation(tsx.Unreparse(arguments[0])).Symbol()
	if symbol == nil {
		return ""
	}
	return symbol.Name
}

func matchesProvider(provider *Provider, call *ast.Node, name, modulePath string, context *model.PerformanceRuleContext) bool {
	if !provider.Methods.Has(name) || !slices.ContainsFunc(provider.Packages, func(prefix string) bool {
		return strings.HasPrefix(modulePath, prefix)
	}) {
		return false
	}
	if provider.File != nil && !provider.File.Test(modulePath) {
		return false
	}
	if provider.Commands == nil {
		return true
	}
	// AWS SDK v3 sends every command through one generic `send`, so the command class names the
	// service; v2 has one client file per service.
	if name == "send" {
		commandName := argumentTypeName(call, context)
		return commandName != "" && provider.Commands.Has(commandName)
	}
	return provider.ClientFile != nil && provider.ClientFile.Test(modulePath)
}

// The method a call names: a renamed import counts as the export it is bound to.
func providerName(call *ast.Node, typeChecker *checker.Checker) string {
	if callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll); ast.IsIdentifier(callee) {
		return exportedName(callee, typeChecker)
	}
	return calledName(call.Expression())
}

func providerOf(call *ast.Node, context *model.PerformanceRuleContext) *Provider {
	name := calledName(call.Expression())
	if importsProvider(ast.GetSourceFileOfNode(call), context) {
		name = providerName(call, context.Checker)
	}
	if name == "" {
		return nil
	}
	// Resolving an unrelated call can force type inference across its entire argument list.
	candidates := providersKey.InProgram(context.Program, providersByMethod)[name]
	if len(candidates) == 0 {
		return nil
	}
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return nil
	}
	declaration := signature.Declaration()
	modulePath, _ := coresyntaxast.ModulePathOf(declaration)
	if modulePath == "" {
		return nil
	}
	owner := ownerName(declaration)
	for _, provider := range candidates {
		if (provider.Owners == nil || owner != "" && provider.Owners.Has(owner)) &&
			matchesProvider(provider, call, name, modulePath, context) {
			return provider
		}
	}
	return nil
}

// Per declaration: the provider call a project wrapper makes once per call, if any.
var wrappedSends = rule.NewKey[map[*ast.Node]*wrappedSend]("R-perf-query-loops-guard.wrappedSends")

func wrappedProviderCall(call *ast.Node, context *model.PerformanceRuleContext) *wrappedSend {
	name := calledName(call.Expression())
	if name == "" || !wrapperName.Test(name) {
		return nil
	}
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return nil
	}
	declaration := signature.Declaration()
	if !coresyntaxast.HasFunctionBody(declaration) || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return nil
	}
	if modulePath, _ := coresyntaxast.ModulePathOf(declaration); modulePath != "" {
		return nil
	}
	cache := wrappedSends.InProgram(context.Program, func() map[*ast.Node]*wrappedSend {
		return make(map[*ast.Node]*wrappedSend)
	})
	if cached, ok := cache[declaration]; ok {
		return cached
	}
	var found *wrappedSend
	body := tsx.Unreparse(declaration.Body())
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found != nil || node != body && ast.IsFunctionLike(node) {
			return
		}
		if ast.IsCallExpression(node) {
			provider := providerOf(node, context)
			if provider != nil && collections.FindRepeatOwner(node, context.Checker) == nil {
				found = &wrappedSend{call: node, provider: provider}
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	cache[declaration] = found
	return found
}

func directMessage(provider *Provider, callee *ast.Node) string {
	return "`" + tsx.Text(ast.GetSourceFileOfNode(callee), callee) + "()` sends one " + provider.Label + " message per item, so every recipient pays its own network round trip and counts against the provider's rate limit separately. Use " + provider.Batch + ". " + personalisationNote
}

func wrappedMessage(provider *Provider, callee *ast.Node) string {
	return "`" + tsx.Text(ast.GetSourceFileOfNode(callee), callee) + "()` sends one " + provider.Label + " message per item through a project helper, so every recipient pays its own network round trip. Add a variant that takes all the recipients and uses " + provider.Batch + ". " + personalisationNote
}

func contextualReason(provider *Provider) string {
	if provider.ContextualReason != "" {
		return provider.ContextualReason
	}
	return provider.Label + " has no batch call that always fits: whether one request can replace the loop depends on whether the messages are identical, and a provider rate limit or per-recipient failure handling may make a loop intentional."
}

func isExpoChunkSource(input *ast.Node, context *model.PerformanceRuleContext) bool {
	if input == nil {
		return false
	}
	value := ast.SkipOuterExpressions(input, ast.OEKAll)
	if ast.IsIdentifier(value) {
		constant := collections.UnchangedConstant(value, context.Checker)
		if constant == nil || constant.Imported || collections.WrittenBindings(constant.Scope, context.Checker).Aliases.Has(value.Text()) {
			return false
		}
		value = ast.SkipOuterExpressions(constant.Binding.Initializer(), ast.OEKAll)
	}
	if !ast.IsCallExpression(value) || calledName(value.Expression()) != "chunkPushNotifications" {
		return false
	}
	signature := context.Checker.GetResolvedSignature(value)
	if signature == nil || signature.Declaration() == nil {
		return false
	}
	modulePath, _ := coresyntaxast.ModulePathOf(signature.Declaration())
	return strings.HasPrefix(modulePath, expoSDK+"/")
}

// Only a whole, unchanged SDK chunk satisfies Expo's batching recommendation.
func sendsExpoChunk(call *ast.Node, owner model.RepeatOwner, context *model.PerformanceRuleContext) bool {
	arguments := tsx.Arguments(call)
	binding := collections.ElementBinding(owner)
	if len(arguments) != 1 || binding == nil || !ast.IsIdentifier(binding) {
		return false
	}
	argument := ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	if !ast.IsIdentifier(argument) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(binding)
	if symbol == nil || symbol != context.Checker.GetSymbolAtLocation(argument) {
		return false
	}
	if collections.MayChangeBefore(symbol, owner, call.Pos(), context.Checker) ||
		collections.WrittenBindings(owner, context.Checker).Aliases.Has(binding.Text()) {
		return false
	}
	if ast.IsFunctionLike(owner) {
		iteration := tsx.Parent(sharedmisc.OutermostExpression(owner))
		switch calledName(iteration.Expression()) {
		case "map", "forEach", "flatMap", "from":
		default:
			return false
		}
	}
	return isExpoChunkSource(collections.IterationInput(owner), context)
}

// NotificationLoopsCheck is check.
func NotificationLoopsCheck(node *ast.Node, context *model.PerformanceRuleContext) {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(node.Expression()), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) && !ast.IsIdentifier(callee) {
		return
	}
	if !context.IsRepeated(node) {
		return
	}
	direct := providerOf(node, context)
	provider := direct
	if direct == nil {
		wrapped := wrappedProviderCall(node, context)
		if wrapped == nil {
			return
		}
		provider = wrapped.provider
	}
	owner := collections.FindRepeatOwner(node, context.Checker)
	if owner == nil || ormorm.IsSequentialByDesign(node, owner) || ormorm.IteratesArrayLiteral(owner) {
		return
	}
	if direct != nil && direct.Label == expoSDK && sendsExpoChunk(node, owner, context) {
		return
	}
	var message string
	if direct != nil {
		message = directMessage(provider, callee)
	} else {
		message = wrappedMessage(provider, callee)
	}
	reportNode := callee
	if ast.IsPropertyAccessExpression(callee) {
		reportNode = callee.Name()
	} else if ast.IsElementAccessExpression(callee) {
		reportNode = callee.AsElementAccessExpression().ArgumentExpression
	}
	var reason string
	if provider.Level == "contextual" {
		reason = contextualReason(provider)
	}
	context.Report(reportNode, notificationLoopsRuleID, message, reason, nil)
}
