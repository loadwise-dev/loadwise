// Package secexposure ports the security exposure site-fix builders: exposure, error-responses, jwt,
// frontend-security-fixes, and backend-security-fixes.
package secexposure

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
)

// Builders returns the site-fix builders ported by this package.
func Builders() sitefix.Registry {
	return sitefix.Registry{
		"cookie-missing-security-flags": fixkit.RequireReview(
			"httpOnly hides the cookie from browser scripts, so client code that reads it stops working.",
			cookieFix,
			nil,
		),
		"cors-origin-regex-unanchored": fixkit.RequireReview(
			"Anchoring the pattern changes which origins the server accepts.",
			corsOriginRegexFix,
			nil,
		),
		"cors-credentials-any-origin": fixkit.RequireReview(
			"Restricts CORS origins to `process.env.ALLOWED_ORIGINS`; configure that env var before deploying.",
			corsCredentialsOriginFix,
			nil,
		),
		"storage-object-public-acl": fixkit.RequireReview(
			"Restricts object ACL to private; use signed URLs if public downloads are needed.",
			storagePublicAclFix,
			nil,
		),
		"secret-in-log":         secretInLogFix,
		"xml-external-entities": xmlExternalEntitiesFix,
		"graphql-introspection-enabled": fixkit.RequireReview(
			"Introspection is switched off in production, which breaks tooling that queries the schema there.",
			graphqlFix,
			nil,
		),
		"nest-validation-without-whitelist": validationPipeFix,
		"error-stack-in-response":           responseFix("stack"),
		"database-error-in-response":        responseFix("message"),
		"jwt-none-algorithm":                jwtNoneFix,
		"jwt-sign-without-expiry":           jwtExpiryFix,
		"dom-xss-sink": fixkit.RequireReview(
			"Switching `innerHTML` to `textContent` renders HTML tags as plain text; use `DOMPurify.sanitize()` if markup is intended.",
			domXssTextContentFix,
			nil,
		),
		"postmessage-missing-origin-check": fixkit.RequireReview(
			"Check that the message listener in this window expects messages from its own origin only.",
			postMessageOriginFix,
			nil,
		),
		"react-dangerously-set-inner-html": fixkit.RequireReview(
			"Confirm `DOMPurify.sanitize` preserves the expected HTML tags and attributes.",
			dangerouslySetInnerHtmlFix,
			nil,
		),
		"express-missing-helmet": fixkit.RequireReview(
			"helmet's default Content-Security-Policy and cross-origin headers can block inline scripts, third-party embeds and cross-origin resources; check they fit the frontend.",
			expressHelmetFix,
			nil,
		),
	}
}
