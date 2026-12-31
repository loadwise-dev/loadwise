package agentreview

// Triage excerpts end up in saved reports, CI artifacts and agent conversations, so they must never carry a value the
// security scanner itself redacts. When in doubt a line is hidden: a redacted line costs some context, a leaked one
// cannot be taken back.

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
)

// Rules whose flagged line is the credential itself.
var credentialRules = map[string]bool{
	"client-env-secret-exposed":            true,
	"committed-secret":                     true,
	"compose-hardcoded-secret":             true,
	"dockerfile-secret-in-build":           true,
	"hardcoded-secret":                     true,
	"jenkinsfile-credential-interpolation": true,
	"jwt-weak-secret-literal":              true,
	"terraform-hardcoded-credential":       true,
}

var (
	sensitiveFileName = jsre.MustCompile(`^(?:\.env(?:\..+)?|\.npmrc|\.pypirc|\.netrc|\.htpasswd|credentials(?:\.json)?|id_(?:rsa|dsa|ecdsa|ed25519))$|\.(?:pem|key|p12|pfx|jks|keystore|ppk|tfvars)$`, "i")
	// A credential-like name assigned a value, quoted or not (`.env`, YAML, compose, properties, shell `export`).
	secretAssignment = jsre.MustCompile("(?:secret|pass(?:w(?:or)?d|phrase)?(?![a-z])|pwd|token|api[_-]?key|private[_-]?key|(?:signing|hmac|encryption|master|access|client)[_-]?key|credential|auth)[\\w-]*[\"'`]?\\s*[:=]\\s*(?:([\"'`])|([^\"'`\\s]{6,}))", "i")
	// Unquoted values that are code rather than a literal: a call, a variable reference or a type annotation.
	codeValue = jsre.MustCompile(`^(?:\$|process\.env\b|os\.environ\b|[\w$.]*\(|(?:string|number|boolean|undefined|null|unknown|any|never)\b[;,)]?$)`, "")
	// Password-only Redis URLs have an empty username.
	urlCredentials  = jsre.MustCompile(`\/\/[^\s/:@]*:[^\s/@]+@`, "")
	keyMaterialLine = jsre.MustCompile("^[\\s\"'`]*[A-Za-z0-9+/=_-]{40,}[\\s\"'`,;]*$", "")
	// A long base64 or hex run with letters and digits anywhere in a line, such as a key under an unknown name. Paths
	// start with a slash or dot, so a long route does not count.
	keyMaterialToken = jsre.MustCompile(`(?<![\w+/=.-])(?=[\w+/=-]*\d)(?=[\w+/=-]*[A-Za-z])[A-Za-z0-9+=_-][\w+/=-]{39,}(?![\w+/=-])`, "")
	privateKeyBegin  = jsre.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY`, "")
	privateKeyEnd    = jsre.MustCompile(`-----END [A-Z ]*PRIVATE KEY`, "")
)

const redactedLine = "<redacted: possible credential>"

// windowsBasename is path.win32.basename, which takes either separator on every platform.
func windowsBasename(file string) string {
	if len(file) >= 2 && file[1] == ':' {
		file = file[2:]
	}
	trimmed := strings.TrimRight(file, `\/`)
	return trimmed[strings.LastIndexAny(trimmed, `\/`)+1:]
}

// withheldExcerptReason is why a finding's excerpt is left out entirely, or "" when a redacted one is safe to show.
func withheldExcerptReason(ruleID, file string) string {
	if credentialRules[ruleID] {
		return "Excerpt withheld: the flagged line holds a credential."
	}
	if sensitiveFileName.Test(windowsBasename(file)) {
		return "Excerpt withheld: the file holds credentials."
	}
	return ""
}

func assignsSecretValue(line string) bool {
	for offset := 0; offset <= len(line); {
		match := secretAssignment.ExecFrom(line, offset)
		if match == nil {
			return false
		}
		if _, quoted := match.Group(1); quoted {
			return true
		}
		if value, _ := match.Group(2); !codeValue.Test(value) {
			return true
		}
		offset = match.End()
	}
	return false
}

// looksLikeCredential also reports a line whose search did not finish, which may hold one.
func looksLikeCredential(line string) (found bool) {
	defer func() {
		if recover() != nil {
			found = true
		}
	}()
	return coreproject.HasProviderCredentialMarker(line) || assignsSecretValue(line) || urlCredentials.Test(line) ||
		keyMaterialLine.Test(line) || keyMaterialToken.Test(line)
}

// A window that starts inside a private key block shows its END line without the BEGIN line; every line before that
// END is key material, short last lines included.
func keyBlockOpenAtStart(lines []string) bool {
	for _, line := range lines {
		if privateKeyBegin.Test(line) {
			return false
		}
		if privateKeyEnd.Test(line) {
			return true
		}
	}
	return false
}

// redactExcerpt replaces every line that may hold a credential, including the whole body of a private key block, and
// every line the scan flagged under a credential rule. flaggedLines holds file line numbers; startLine is the first
// line's.
func redactExcerpt(lines []string, startLine int, flaggedLines map[int]bool) []string {
	insideKeyBlock := keyBlockOpenAtStart(lines)
	redacted := make([]string, len(lines))
	for index, line := range lines {
		if privateKeyBegin.Test(line) {
			insideKeyBlock = true
		}
		redact := insideKeyBlock || flaggedLines[startLine+index] || looksLikeCredential(line)
		if privateKeyEnd.Test(line) {
			insideKeyBlock = false
		}
		redacted[index] = line
		if redact {
			redacted[index] = redactedLine
		}
	}
	return redacted
}
