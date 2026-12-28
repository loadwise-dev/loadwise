package collections

import "testing"

func TestEmailLoaderCallMatchesOriginalPattern(t *testing.T) {
	for _, source := range []string{
		"",
		"import",
		"import type { Message } from './types'; import { send as deliver } from './mail'",
		"export { WelcomeEmail as Mail } from './WelcomeEmail'",
		"const load = require; load(name)",
		"module['require']('./mail')",
		"module.require /* comment */ (moduleName)",
		"const required = true; const prerequire = 1",
		"required; prerequire; require(name)",
		"requirerequire; import { send } from './mail'",
		"required; import /* comment */ (name)",
		"import(name); const requiresApproval = true",
		"REQUIRE(name); Import(name)",
		"requ\xffire; import\xff(name)",
		"required; \xffimport\ufeff(name)",
		"required; prerequire; \xffrequire\xff",
		"import.meta.url",
		"import { helper } from './helpers'; await import('./WelcomeEmail')",
		"import type { T } from './types'; import/* bundled */ (name)",
		"import // eager\n(name)",
		"preimport(name); import (next)",
		"préimport(name)",
		"importimport(name)",
		"import { م } from './mail'; import \uFEFF\u00a0(name)",
	} {
		if got, want := hasLoaderCall(source), loaderCall.Test(source); got != want {
			t.Errorf("hasLoaderCall(%q) = %t, want %t", source, got, want)
		}
	}
}

func TestEmailLoaderRequireBoundaries(t *testing.T) {
	// regexp2 classifies the adjacent rune, including letters, marks and digits outside ASCII.
	neighbors := []string{"", "x", "1", "_", "$", ".", " ", "é", "م", "３", "\u0301", "🙂", "\xff", "\xe2\x82"}
	for _, left := range neighbors {
		for _, right := range neighbors {
			source := left + "require" + right
			if got, want := hasLoaderCall(source), loaderCall.Test(source); got != want {
				t.Errorf("hasLoaderCall(%q) = %t, want %t", source, got, want)
			}
		}
	}
}

func TestEmailNodeModulesFolderMatchesOriginalPattern(t *testing.T) {
	for _, file := range []string{
		"", "/src/Email.tsx", "/src/my_Email.tsx", "/src/node_module/Email.tsx",
		"/node_modules/Email.jsx", "C:\\NODE_MODULES\\Email.tsx", "é/NoDe_MoDuLeS\\Email.tsx",
		"/node-moduleS/Email.tsx", "/node_moduleſ/Email.tsx", "\xff/NODE_modules/\xff",
	} {
		if got, want := hasNodeModulesFolder(file), nodeModulesFolder.Test(file); got != want {
			t.Errorf("hasNodeModulesFolder(%q) = %t, want %t", file, got, want)
		}
	}
}

func TestEmailLoaderImportWhitespace(t *testing.T) {
	const separators = "\t\n\v\f\r \u0085\u00a0\u1680\u180e\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u200b\u2028\u2029\u202f\u205f\u3000\ufeff"
	for _, separator := range separators {
		for _, ending := range []string{"(name)", "/*comment*/(name)"} {
			source := "import" + string(separator) + ending
			if got, want := hasLoaderCall(source), loaderCall.Test(source); got != want {
				t.Errorf("hasLoaderCall(%q) = %t, want %t", source, got, want)
			}
		}
	}
}
