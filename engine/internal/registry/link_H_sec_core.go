//go:build !lwonly || lwonly_H_sec_core

package registry

import (
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/sec"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/seccore"
)

// H-sec-core registers no rule; this file hands the security analyzer the part of its report function that lives in
// that unit (lib/security/core/file-context.ts). The analyzer cannot import the unit itself: H-sec-core sits on top
// of the performance rules, so every unit build would link all of them. A unit build adds this file with
// `build.mjs --unit <unit> --with H-sec-core`.

// securityFileContexts is `fileContext` of analyzeFile: one per source file, so its test-source answer is resolved
// once.
var securityFileContexts = rule.NewKey[*seccore.FileContext]("sec.file-context")

func init() {
	sec.LinkFileTestSourceReason(func(context *rule.Context) string {
		fileContext := securityFileContexts.InFile(context, func() *seccore.FileContext { return seccore.CreateFileContext(context) })
		return fileContext.TestSourceReason()
	})
}
