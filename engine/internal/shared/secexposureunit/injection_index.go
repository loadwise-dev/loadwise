// Port of lib/security/injection/index.ts.
// Keyed by ts.SyntaxKind name; each check is (node, context) => void and reports through
// context.report.
package secexposureunit

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/filesinjection"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/injectionmysql"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/injectionrequestforgery"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/scopedrizzle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// injectionModule is `import * as injection` of analyze.ts: the `checks` table of injection/index.ts.
func injectionModule() model.SecurityCheckModule {
	table := newCheckTable()
	table.addFrom("CallExpression", &injectionrequestforgery.SqlNamespace)
	table.add("CallExpression", injectionmysql.NosqlCheck)
	table.addFrom("CallExpression", &scopedrizzle.MysqlObjectPlaceholderNamespace)
	table.add("CallExpression",
		injectionmysql.PrismaOperatorsCheck,
		filesinjection.LdapCheck,
		filesinjection.CommandCheck,
		filesinjection.CommandCheckExecutable,
		filesinjection.CheckCode,
		filesinjection.CheckDeserialization,
		filesinjection.CheckTemplate,
		injectionmysql.RegexCheckCall,
		injectionmysql.RedosCheckCall,
		filesinjection.CheckEscapeReplace,
	)
	table.addFrom("CallExpression", &injectionrequestforgery.XpathNamespace)
	table.add("NewExpression", filesinjection.CheckCode, injectionmysql.RegexCheckCall)
	table.add("PropertyAssignment", injectionmysql.CheckRegexOperator)
	table.add("ShorthandPropertyAssignment", injectionmysql.CheckRegexOperator)
	table.add("TaggedTemplateExpression", filesinjection.CommandTemplateCheckTemplate)
	return table.module()
}
