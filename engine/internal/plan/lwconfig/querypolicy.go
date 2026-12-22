package lwconfig

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

var (
	policyName          = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	qualifiedKnexName   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\.[A-Za-z_][A-Za-z0-9_]*$`)
	policyModuleName    = regexp.MustCompile(`^(?:#|@(?:[\w-][\w.-]*)?/)?[\w-][\w.-]*(?:/[\w-][\w.-]*)*$`)
	parallelReadExport  = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)
	queryScopeSections  = []string{"prismaScopes", "drizzleScopes", "kyselyScopes", "typeormScopes", "sequelizeScopes", "mongooseScopes", "mongodbScopes", "mikroOrmScopes", "knexScopes"}
	queryPolicySections = append(slices.Clone(queryScopeSections), "parallelReads", "fireAndForget")
)

func stableModuleName(value any) bool {
	text, isString := value.(string)
	return isString && policyModuleName.MatchString(text)
}

func sortedKeys(object *rule.Object) string {
	keys := ownKeys(object)
	slices.Sort(keys)
	return strings.Join(keys, ",")
}

// ValidateQueryPolicy is validateQueryPolicy of lib/performance/query-loops/query-policy.ts. parallelReads stays the
// list of the config, from which the rule builds its index.
func ValidateQueryPolicy(policy any) (*rule.Object, error) {
	object, isObject := asObject(policy)
	var keys []string
	if isObject {
		keys = ownKeys(object)
	}
	if !isObject || len(keys) == 0 || slices.ContainsFunc(keys, func(key string) bool { return !slices.Contains(queryPolicySections, key) }) {
		return nil, errors.New("Expected a query policy containing " + strings.Join(queryScopeSections, ", ") + ", parallelReads or fireAndForget.")
	}
	validated := rule.NewObject()
	for _, section := range queryScopeSections {
		if !hasOwn(object, section) {
			continue
		}
		scopes, isScopes := asObject(get(object, section))
		if !isScopes || len(ownKeys(scopes)) == 0 {
			return nil, errors.New("Expected a nonempty " + section + " policy.")
		}
		drizzle := section == "drizzleScopes"
		expectedKeys := "export,field,from"
		if drizzle {
			expectedKeys = "export,field,from,tableFrom"
		}
		checked := rule.NewObject()
		for _, name := range ownKeys(scopes) {
			scope, isScope := asObject(get(scopes, name))
			var field, exported string
			valid := (policyName.MatchString(name) || (section == "knexScopes" && qualifiedKnexName.MatchString(name))) &&
				isScope && sortedKeys(scope) == expectedKeys
			if valid {
				var fieldIsString, exportIsString bool
				field, fieldIsString = get(scope, "field").(string)
				exported, exportIsString = get(scope, "export").(string)
				valid = fieldIsString && field != "" && field != "__proto__" && (drizzle || policyName.MatchString(field)) &&
					exportIsString && policyName.MatchString(exported) && stableModuleName(get(scope, "from")) &&
					(!drizzle || stableModuleName(get(scope, "tableFrom")))
			}
			if !valid {
				return nil, errors.New("Invalid " + section + " entry. Supply literal names and stable module specifiers.")
			}
			if section == "prismaScopes" && slices.Contains([]string{"AND", "OR", "NOT"}, field) {
				return nil, errors.New("Prisma exposes AND, OR and NOT as logical filters. Choose a distinct Prisma scalar field name and use @map to preserve the database column name.")
			}
			checked.Set(name, ordered(scope))
		}
		validated.Set(section, checked)
	}
	if hasOwn(object, "fireAndForget") {
		names, isList := get(object, "fireAndForget").([]any)
		valid := isList && len(names) > 0
		for _, name := range names {
			text, isString := name.(string)
			valid = valid && isString && policyName.MatchString(text)
		}
		if !valid {
			return nil, errors.New("fireAndForget requires a nonempty array of function or method names.")
		}
		validated.Set("fireAndForget", names)
	}
	if hasOwn(object, "parallelReads") {
		groups := get(object, "parallelReads")
		if err := validateParallelReads(groups); err != nil {
			return nil, err
		}
		validated.Set("parallelReads", groups)
	}
	return validated, nil
}

// validateParallelReads is validateParallelReads of lib/performance/query-loops/parallel-reads-policy.ts.
func validateParallelReads(raw any) error {
	entries, isList := raw.([]any)
	if !isList || len(entries) == 0 {
		return errors.New("parallelReads requires a nonempty array of read groups.")
	}
	for _, item := range entries {
		entry, isEntry := asObject(item)
		valid := isEntry && sortedKeys(entry) == "exports,from" && stableModuleName(get(entry, "from"))
		if valid {
			exports, isExports := get(entry, "exports").([]any)
			seen := map[any]bool{}
			valid = isExports && len(exports) >= 2
			for _, name := range exports {
				text, isString := name.(string)
				valid = valid && isString && parallelReadExport.MatchString(text) && !seen[text]
				seen[text] = true
			}
		}
		if !valid {
			return errors.New("Each parallelReads group requires a stable module name and at least two distinct named exports.")
		}
	}
	return nil
}
