// Port of lib/security/request-forgery/index.ts.
// Keyed by ts.SyntaxKind name; each check is (node, context) => void and reports through
// context.report.
package secexposureunit

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/injectionmysql"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/injectionrequestforgery"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/requestforgeryrootcookie"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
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

// The checks of request-forgery/{ssrf,zip-slip,tar-preserve-paths,upload-client-names}.ts and
// auth-crypto/file-route-rate-limits.ts have no unit of their own; they run through the entries below.
func init() {
	const (
		ssrfRule      = "ssrf-request-url"
		zipSlipRule   = "zip-slip-extraction"
		rateLimitRule = "auth-route-without-rate-limit"
	)
	registerCheck(sec.HookCall, "request-forgery/ssrf#checkRequestUrl", requestforgeryrootcookie.CheckRequestUrl, ssrfRule)
	registerCheck(sec.HookCall, "request-forgery/zip-slip#checkArchiveWrite", requestforgeryrootcookie.CheckArchiveWrite, zipSlipRule)
	registerCheck(sec.HookCall, "request-forgery/tar-preserve-paths#checkTarExtract", requestforgeryrootcookie.CheckTarExtract, zipSlipRule)
	registerCheck(sec.HookCall, "request-forgery/upload-client-names#checkUploadWrite", requestforgeryupload.CheckUploadWrite, authcryptoplaintext.RuleId)
	registerCheck(sec.HookNew, "request-forgery/tar-preserve-paths#checkTarUnpack", requestforgeryrootcookie.CheckTarUnpack, zipSlipRule)
	registerCheck(sec.HookNew, "request-forgery/upload-client-names#checkFormidableRename", requestforgeryupload.CheckFormidableRename, authcryptoplaintext.RuleId)
	registerCheck(sec.HookSourceFile, "auth-crypto/file-route-rate-limits#checkFileRoutes", requestforgeryupload.CheckFileRoutes, rateLimitRule)
}
