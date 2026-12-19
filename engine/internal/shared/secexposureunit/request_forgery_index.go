// Port of lib/security/request-forgery/index.ts.
// Keyed by ts.SyntaxKind name; each check is (node, context) => void and reports through
// context.report.
package secexposureunit

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptoplaintext"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/injectionmysql"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/injectionrequestforgery"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/requestforgeryrootcookie"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestforgeryupload"
)

// requestForgeryModule is `import * as requestForgery` of analyze.ts: the `checks` table of request-forgery/index.ts.
func requestForgeryModule() model.SecurityCheckModule {
	table := newCheckTable()
	table.add("CallExpression",
		requestforgeryrootcookie.CheckRequestUrl,
		injectionrequestforgery.CheckFilePath,
		requestforgeryrootcookie.CheckArchiveWrite,
		requestforgeryrootcookie.CheckTarExtract,
		injectionmysql.CheckRedirectCall,
		authcryptoplaintext.CheckDiskStorage,
		requestforgeryupload.CheckUploadWrite,
	)
	table.add("NewExpression", requestforgeryrootcookie.CheckTarUnpack, requestforgeryupload.CheckFormidableRename)
	table.add("ReturnStatement", injectionmysql.CheckNestRedirect)
	return table.module()
}
