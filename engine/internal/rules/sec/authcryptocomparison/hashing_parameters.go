// Port of lib/security/auth-crypto/hashing-parameters.ts.
//
// weak-password-hash, parameter half: a password hashing function (argon2, PBKDF2, scrypt) whose
// work factors are set below the OWASP Password Storage Cheat Sheet minimums.
package authcryptocomparison

import (
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const ruleId = "weak-password-hash"

var argon2Modules = []string{"argon2", "@node-rs/argon2"}
var argon2HashFunctions = map[string]bool{"hash": true, "hashSync": true, "hashRaw": true, "hashRawSync": true}

// argon2Cost is the memory and time cost each library uses when the option is left out.
type argon2Cost struct {
	memoryCost float64
	timeCost   float64
}

var argon2Defaults = map[string]argon2Cost{
	"argon2":          {memoryCost: 65536, timeCost: 3},
	"@node-rs/argon2": {memoryCost: 19456, timeCost: 2},
}

// OWASP's equivalent argon2id settings: the memory (KiB) needed at time cost 1, 2, 3, 4 and 5 or more.
var owaspArgon2MemoryByTimeCost = []float64{47104, 19456, 12288, 9216, 7168}

const baselineArgon2TimeCost = 2
const defaultMinimumArgon2MemoryCost = 19456

// OWASP's PBKDF2 iteration minimums per digest.
var owaspPbkdf2Iterations = map[string]float64{"sha1": 1_300_000, "sha256": 600_000, "sha512": 210_000}

const baselinePbkdf2Digest = "sha256"
const defaultMinimumPbkdf2Iterations = 600_000

// OWASP's floor is 2^17; from 2^15 on, block size 8 needs `maxmem` raised past Node's 32 MiB default.
const defaultMinimumScryptCost = 1 << 15
const pbkdf2IterationsIndex = 2
const pbkdf2DigestIndex = 4
const scryptOptionsIndex = 3
const evaluationDepthLimit = 8

type hashMinimums struct {
	argon2MemoryCost float64
	pbkdf2Iterations float64
	scryptCost       float64
}

var minimumsByContext = rule.NewKey[*hashMinimums]("authcryptocomparison.minimumsByContext")

func configuredMinimums(context *model.SecurityRuleContext) *hashMinimums {
	return minimumsByContext.InFile(context.Context, func() *hashMinimums {
		directory := context.Scan.Policy.ProjectDirectory()
		relativeFile := ""
		if directory != "" {
			relativeFile = sharedcore.RelativeToBase(context.FS(), directory, context.File.FileName())
		}
		options := context.Scan.Policy.RuleOptions(ruleId, relativeFile)
		option := func(name string, fallback float64) float64 {
			if value, isNumber := optionNumber(options, name); isNumber {
				return value
			}
			return fallback
		}
		return &hashMinimums{
			argon2MemoryCost: option("minArgon2MemoryCost", defaultMinimumArgon2MemoryCost),
			pbkdf2Iterations: option("minPbkdf2Iterations", defaultMinimumPbkdf2Iterations),
			scryptCost:       option("minScryptCost", defaultMinimumScryptCost),
		}
	})
}

// toInt32 is the ToInt32 conversion of the bitwise operators.
func toInt32(value float64) int32 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return int32(uint32(int64(math.Mod(math.Trunc(value), 4294967296))))
}

// exponentiate is `left ** right`: Math.pow differs from Go's at the edges (1 ** Infinity is NaN).
func exponentiate(left float64, right float64) float64 {
	if math.IsNaN(right) || (math.Abs(left) == 1 && math.IsInf(right, 0)) {
		return math.NaN()
	}
	return math.Pow(left, right)
}

// A number the code spells out: a literal, a const, `2 ** 16`, `64 * 1024` or `1 << 16`. The depth is 0 for the first
// call.
func numericValue(expression *ast.Node, typeChecker *checker.Checker, depth int) (float64, bool) {
	node := secexposure.ResolveConstant(expression, typeChecker, 0)
	if !ast.IsBinaryExpression(node) || depth > evaluationDepthLimit {
		return literalCost(node, typeChecker, nil)
	}
	binary := node.AsBinaryExpression()
	left, hasLeft := numericValue(binary.Left, typeChecker, depth+1)
	right, hasRight := numericValue(binary.Right, typeChecker, depth+1)
	if !hasLeft || !hasRight {
		return 0, false
	}
	switch binary.OperatorToken.Kind {
	case ast.KindAsteriskAsteriskToken:
		return exponentiate(left, right), true
	case ast.KindAsteriskToken:
		return left * right, true
	case ast.KindLessThanLessThanToken:
		return float64(toInt32(left) << (uint32(toInt32(right)) & 31)), true
	}
	return 0, false
}

// The options object literal a call receives, unless a spread could override what it spells out.
func optionsObject(argument *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if argument == nil {
		return nil
	}
	node := secexposure.ResolveConstant(argument, context.Checker, 0)
	if !ast.IsObjectLiteralExpression(node) || secexposure.HasSpread(node) {
		return nil
	}
	passed := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if ast.IsIdentifier(passed) && isMutated(passed, context) {
		return nil
	}
	return node
}

// `options.memoryCost = 65536`, `delete options.cost` or `Object.assign(options, ...)` after
// `const options = { ... }` changes what the call receives, so the initializer no longer tells.
func isMutated(identifier *ast.Node, context *model.SecurityRuleContext) bool {
	for _, reference := range coresyntaxast.ReferencesOf(identifier, context.File.AsNode(), context.Checker) {
		parent := tsx.Parent(reference)
		if ast.IsCallExpression(parent) {
			if astkit.Argument(parent, 0) == reference && strings.HasSuffix(context.NodeText(parent.Expression()), "Object.assign") {
				return true
			}
			continue
		}
		if (!ast.IsPropertyAccessExpression(parent) && !ast.IsElementAccessExpression(parent)) || tsx.Unreparse(parent.Expression()) != reference {
			continue
		}
		use := tsx.Parent(parent)
		if ast.IsDeleteExpression(use) || ast.IsPrefixUnaryExpression(use) || ast.IsPostfixUnaryExpression(use) {
			return true
		}
		if ast.IsBinaryExpression(use) &&
			tsx.Unreparse(use.AsBinaryExpression().Left) == parent &&
			use.AsBinaryExpression().OperatorToken.Kind >= ast.KindFirstAssignment &&
			use.AsBinaryExpression().OperatorToken.Kind <= ast.KindLastAssignment {
			return true
		}
	}
	return false
}

func optionValue(options *ast.Node, name string) *ast.Node {
	property := secexposure.FindProperty(options, name)
	if property == nil {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	return property.Name()
}

func isArgon2d(value *ast.Node, typeChecker *checker.Checker) bool {
	node := secexposure.ResolveConstant(value, typeChecker, 0)
	if ast.IsNumericLiteral(node) {
		return node.Text() == "0"
	}
	name := ""
	if ast.IsPropertyAccessExpression(node) {
		name = node.Name().Text()
	} else if ast.IsIdentifier(node) {
		name = node.Text()
	}
	return jskit.ToLowerCase(name) == "argon2d"
}

func checkArgon2(call *ast.Node, module string, context *model.SecurityRuleContext) {
	options := optionsObject(astkit.Argument(call, 1), context)
	if options == nil {
		return
	}
	algorithmOption := "algorithm"
	if module == "argon2" {
		algorithmOption = "type"
	}
	algorithm := optionValue(options, algorithmOption)
	if algorithm != nil && isArgon2d(algorithm, context.Checker) {
		context.Report(
			algorithm,
			ruleId,
			"argon2d is open to side-channel attacks when it hashes passwords. Use argon2id, the library default.",
			"",
			nil,
		)
	}
	memoryNode := optionValue(options, "memoryCost")
	timeNode := optionValue(options, "timeCost")
	reported := memoryNode
	if reported == nil {
		reported = timeNode
	}
	if reported == nil {
		return
	}
	defaults := argon2Defaults[module]
	memoryCost, hasMemoryCost := defaults.memoryCost, true
	if memoryNode != nil {
		memoryCost, hasMemoryCost = numericValue(memoryNode, context.Checker, 0)
	}
	timeCost, hasTimeCost := defaults.timeCost, true
	if timeNode != nil {
		timeCost, hasTimeCost = numericValue(timeNode, context.Checker, 0)
	}
	if !hasTimeCost {
		return
	}
	if math.IsNaN(timeCost) || math.IsInf(timeCost, 0) || math.Trunc(timeCost) != timeCost || timeCost < 1 {
		context.Report(reported, ruleId, "argon2 timeCost must be a positive integer. Set a valid number of passes.", "", nil)
		return
	}
	if !hasMemoryCost {
		return
	}
	minimum := configuredMinimums(context).argon2MemoryCost
	tableMemory := owaspArgon2MemoryByTimeCost[int(math.Min(timeCost, float64(len(owaspArgon2MemoryByTimeCost))))-1]
	required := math.Ceil(tableMemory * minimum / defaultMinimumArgon2MemoryCost)
	if memoryCost >= required {
		return
	}
	context.Report(
		reported,
		ruleId,
		"argon2 memoryCost "+jskit.NumberToString(memoryCost)+" KiB with timeCost "+jskit.NumberToString(timeCost)+" is below the "+jskit.NumberToString(required)+" KiB that time cost needs, so each password guess is cheap on a GPU. Use at least "+jskit.NumberToString(minimum)+" KiB with timeCost "+jskit.NumberToString(baselineArgon2TimeCost)+", or more memory for fewer passes.",
		"",
		nil,
	)
}

func checkPbkdf2(call *ast.Node, context *model.SecurityRuleContext) {
	iterationsNode := astkit.Argument(call, pbkdf2IterationsIndex)
	var digestNode *ast.Node
	if digestArgument := astkit.Argument(call, pbkdf2DigestIndex); digestArgument != nil {
		digestNode = secexposure.ResolveConstant(digestArgument, context.Checker, 0)
	}
	if iterationsNode == nil || digestNode == nil || !ast.IsStringLiteralLike(digestNode) {
		return
	}
	digest := strings.Replace(jskit.ToLowerCase(digestNode.Text()), "-", "", 1)
	if digest == "md5" || digest == "ripemd160" {
		context.Report(
			digestNode,
			ruleId,
			"Use PBKDF2 with SHA-256 and an appropriate work factor instead of this legacy digest.",
			"",
			nil,
		)
		return
	}
	tableIterations, hasTableIterations := owaspPbkdf2Iterations[digest]
	// `owaspPbkdf2Iterations[digest]` also reads inherited properties: `constructor` and `__proto__` are not undefined.
	if digest == "constructor" || digest == "__proto__" {
		tableIterations, hasTableIterations = math.NaN(), true
	}
	iterations, hasIterations := numericValue(iterationsNode, context.Checker, 0)
	if !hasTableIterations || !hasIterations {
		return
	}
	minimum := configuredMinimums(context).pbkdf2Iterations
	required := math.Ceil(tableIterations * minimum / owaspPbkdf2Iterations[baselinePbkdf2Digest])
	if iterations >= required {
		return
	}
	context.Report(
		iterationsNode,
		ruleId,
		"PBKDF2 with "+digest+" and "+jskit.NumberToString(iterations)+" iterations is below the minimum of "+jskit.NumberToString(required)+" for a password, so each guess is cheap. Use at least "+jskit.NumberToString(required)+" iterations, or argon2id.",
		"",
		nil,
	)
}

// Only a cost the code spells out is judged: Node's default cost (N=16384) is left alone.
func checkScrypt(call *ast.Node, context *model.SecurityRuleContext) {
	options := optionsObject(astkit.Argument(call, scryptOptionsIndex), context)
	var costNode *ast.Node
	if options != nil {
		costNode = optionValue(options, "N")
		if costNode == nil {
			costNode = optionValue(options, "cost")
		}
	}
	if costNode == nil {
		return
	}
	cost, hasCost := numericValue(costNode, context.Checker, 0)
	if !hasCost {
		return
	}
	minimum := configuredMinimums(context).scryptCost
	if cost >= minimum {
		return
	}
	context.Report(
		costNode,
		ruleId,
		"scrypt cost N="+jskit.NumberToString(cost)+" is below the minimum of "+jskit.NumberToString(minimum)+" for a password, so each guess is cheap. Use N of at least "+jskit.NumberToString(minimum)+" and pass `maxmem` above 128 \u00d7 N \u00d7 block size, since Node's 32 MiB default only fits N up to 16384 at block size 8.",
		"",
		nil,
	)
}

func CheckWeakHashParameters(call *ast.Node, context *model.SecurityRuleContext) {
	if !secexposure.FileMentions(context.File, []string{"argon2", "pbkdf2", "scrypt"}) {
		return
	}
	if underTestEnvironmentBranch(call, context.Checker) {
		return
	}
	argon2Function, isArgon2Function := secexposure.LibraryFunction(call, context, argon2Modules)
	if isArgon2Function && argon2Function != "" && argon2HashFunctions[argon2Function] {
		if info := secexposure.LibraryInfo(call, context); info != nil && stringValue(info.Module) != "" {
			checkArgon2(call, *info.Module, context)
		}
		return
	}
	cryptoFunction, isCryptoFunction := secexposure.LibraryFunction(call, context, []string{"crypto"})
	// PBKDF2 and scrypt also derive encryption keys, so only a password-named input is judged.
	if !isCryptoFunction || cryptoFunction == "" || astkit.Argument(call, 0) == nil || !containsPasswordName(astkit.Argument(call, 0)) {
		return
	}
	if cryptoFunction == "pbkdf2" || cryptoFunction == "pbkdf2Sync" {
		checkPbkdf2(call, context)
	} else if cryptoFunction == "scrypt" || cryptoFunction == "scryptSync" {
		checkScrypt(call, context)
	}
}
