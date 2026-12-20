package migrations

import (
	"math"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// Port of postgres-settings.ts: the lock_timeout and search_path effects of SET, RESET and set_config().

type settings struct {
	changesSearchPath bool
	lockTimeout       *lockTimeout
}

var millisecondsPerUnit = map[string]float64{"us": 0.001, "ms": 1, "s": 1000, "min": 60000, "h": 3600000, "d": 86400000}

var nextSmallerUnitMilliseconds = map[string]float64{
	"ms": millisecondsPerUnit["us"], "s": millisecondsPerUnit["ms"], "min": millisecondsPerUnit["s"],
	"h": millisecondsPerUnit["min"], "d": millisecondsPerUnit["h"],
}

const maxPostgresInteger = 2_147_483_647

var timeoutDuration = jsre.MustCompile(`^([+-]?\d+(?:\.\d+)?)\s*(us|ms|s|min|h|d)?$`, "")

// jsRound is Math.round: halves round towards +Infinity.
func jsRound(value float64) float64 {
	floor := math.Floor(value)
	if value-floor >= 0.5 {
		return floor + 1
	}
	return floor
}

func roundToEven(value float64) float64 {
	floor := math.Floor(value)
	if value-floor == 0.5 && math.Mod(floor, 2) == 0 {
		return floor
	}
	return jsRound(value)
}

func timeoutValue(node any) string {
	constant := field(node, "A_Const")
	value, ok := stringOf(field(constant, "sval", "sval"))
	if !ok {
		value, ok = stringOf(field(constant, "fval", "fval"))
	}
	if !ok {
		value = ""
		if ival := field(constant, "ival"); truthy(ival) {
			number, isNumber := field(ival, "ival").(float64)
			if !isNumber {
				number = 0
			}
			value = jskit.NumberToString(number)
		}
	}
	duration := timeoutDuration.Exec(jskit.Trim(value))
	if duration == nil {
		return "unknown"
	}
	unit, hasUnit := duration.Group(2)
	scale := millisecondsPerUnit["ms"]
	if hasUnit {
		scale = millisecondsPerUnit[unit]
	}
	amount, _ := strconv.ParseFloat(strings.TrimPrefix(duration.Groups[1], "+"), 64)
	milliseconds := amount * scale
	converted := milliseconds
	if smaller, known := nextSmallerUnitMilliseconds[unit]; hasUnit && known && smaller != 0 {
		converted = roundToEven(milliseconds/smaller) * smaller
	}
	timeout := roundToEven(converted)
	if timeout == 0 {
		return "disabled"
	}
	if timeout > 0 && timeout <= maxPostgresInteger {
		return "enabled"
	}
	return "unknown"
}

func variableSettings(statement any) settings {
	name, _ := stringOf(field(statement, "name"))
	kind, _ := stringOf(field(statement, "kind"))
	result := settings{changesSearchPath: name == "search_path" || name == "role" || kind == "VAR_RESET_ALL"}
	if name != "lock_timeout" && kind != "VAR_RESET_ALL" {
		return result
	}
	value := "unknown"
	if kind == "VAR_SET_VALUE" {
		var argument any
		if args := items(field(statement, "args")); len(args) > 0 {
			argument = args[0]
		}
		value = timeoutValue(argument)
	}
	scope := "session"
	if truthy(field(statement, "is_local")) {
		scope = "local"
	}
	result.lockTimeout = &lockTimeout{Value: value, Scope: scope}
	return result
}

// directSetConfig is the arguments of a target that is set_config(...) or pg_catalog.set_config(...), else nil.
func directSetConfig(target any) []any {
	call := field(target, "ResTarget", "val", "FuncCall")
	parts, isList := field(call, "funcname").([]any)
	if !isList {
		return nil
	}
	names := make([]string, len(parts))
	for index, part := range parts {
		names[index], _ = stringOf(field(part, "String", "sval"))
	}
	if joined := strings.Join(names, "."); joined == "set_config" || joined == "pg_catalog.set_config" {
		if args, ok := field(call, "args").([]any); ok {
			return args
		}
	}
	return nil
}

func settingName(args []any) any {
	if len(args) == 0 {
		return nil
	}
	return field(args[0], "A_Const", "sval", "sval")
}

func selectedSettings(statement any) settings {
	targets := items(field(statement, "targetList"))
	var setting []any
	result := settings{}
	for _, target := range targets {
		args := directSetConfig(target)
		if setting == nil && settingName(args) == "lock_timeout" {
			setting = args
		}
		if settingName(args) == "search_path" {
			result.changesSearchPath = true
		}
	}
	if setting == nil {
		return result
	}
	var local any
	if len(setting) > 2 {
		local = field(setting[2], "A_Const", "boolval")
	}
	unconditional := len(targets) == 1
	for _, clause := range []string{"fromClause", "whereClause", "withClause", "limitCount", "limitOffset"} {
		if truthy(field(statement, clause)) {
			unconditional = false
		}
	}
	value := "unknown"
	if unconditional {
		var argument any
		if len(setting) > 1 {
			argument = setting[1]
		}
		value = timeoutValue(argument)
	}
	scope := "unknown"
	if truthy(local) {
		scope = "session"
		if truthy(field(local, "boolval")) {
			scope = "local"
		}
	}
	result.lockTimeout = &lockTimeout{Value: value, Scope: scope}
	return result
}
