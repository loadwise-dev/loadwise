// Package secinput holds the security site-fix builders for input validation and crypto: injection, authentication and
// request forgery fixes.
package secinput

import "github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"

// Builders returns the site-fix builders ported by this package.
func Builders() sitefix.Registry {
	return sitefix.Registry{
		"nosql-operator-injection":      nosqlOperatorFix,
		"regex-from-input":              regexFromInputWrappedFix,
		"mysql-dynamic-query-text":      mysqlDynamicQueryFix,
		"prisma-raw-unsafe-dynamic":     prismaRawUnsafeFix,
		"upload-client-filename":        uploadClientFilenameWrappedFix,
		"open-redirect":                 openRedirectWrappedFix,
		"path-traversal":                pathTraversalWrappedFix,
		"tls-verification-disabled":     tlsVerificationFix,
		"bcrypt-low-cost":               bcryptCostFix,
		"insecure-random-for-secret":    insecureRandomFix,
		"jwt-verify-without-algorithms": jwtVerifyFix,
		"insecure-cipher":               insecureCipherWrappedFix,
		"weak-hash":                     weakHashFix,
	}
}
