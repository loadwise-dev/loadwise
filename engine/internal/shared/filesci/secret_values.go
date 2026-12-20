// Port of lib/security/files/secret-values.ts.
package filesci

import (
	"math"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// What counts as a secret-looking key and a real (non-placeholder) value, shared by .env,
// Dockerfile and compose checks.

var secretWords = jskit.NewSet(
	"SECRET",
	"TOKEN",
	"PASSWORD",
	"PASSWD",
	"PASS",
	"PASSPHRASE",
	"PWD",
	"APIKEY",
	"CREDENTIALS",
)
var secretWordPairs = jskit.NewSet(
	"API_KEY",
	"PRIVATE_KEY",
	"ACCESS_KEY",
	"SECRET_KEY",
	"ENCRYPTION_KEY",
	"SIGNING_KEY",
	"APP_KEY",
	"MASTER_KEY",
)

// A trailing word like these means the key holds a setting about a secret, not the secret itself.
var settingSuffixes = jskit.NewSet(
	"ALGORITHM",
	"AUDIENCE",
	"DURATION",
	"ENABLED",
	"EXPIRATION",
	"EXPIRES",
	"EXPIRY",
	"FILE",
	"HEADER",
	"ISSUER",
	"LENGTH",
	"MAX",
	"MIN",
	"MS",
	"NAME",
	"PATH",
	"PREFIX",
	"REGEX",
	"SECONDS",
	"TTL",
	"TYPE",
)

// Frameworks ship these variables to the browser on purpose.
var publicPrefix = jsre.MustCompile(`^(?:NEXT_PUBLIC|NUXT_PUBLIC|EXPO_PUBLIC|VITE|REACT_APP|PUBLIC)_`, "")

const minimumSecretLength = 8

var placeholderPattern = jsre.MustCompile(
	`change.?me|example|sample|dummy|fake|placeholder|your[-_ ]|<[^<>]*>|\$\{|\$\(|\{\{|\*{3}|\.{3}|here$|(?:^|[-_])unused$`, "i")

// Short markers that a random token can also contain by chance, so they count only in readable text.
var readablePlaceholderPattern = jsre.MustCompile(`xxx|todo|replace|insert|(?:^|[^a-z])(?:test|testing|dev)(?:[^a-z]|$)`, "i")

// References point at a secret stored elsewhere; op://, vault://, aws-sm://, gcp-sm://,
// azure-kv://, kms:// and AWS secret/KMS ARNs are secret-manager references.
var secretReference = jsre.MustCompile(`^(?:\$|\.\/|file:|(?:op|vault|aws-sm|gcp-sm|sm|azure-kv|kms):\/\/|arn:aws:(?:secretsmanager|kms):)`, "i")

// An absolute path has a second segment or a file extension, and no base64 padding or `+`.
var absolutePathShape = jsre.MustCompile(`^\/(?=[^+=]*$)(?:.*\/|.*\.\w+$)`, "")

// Random tokens mix upper case, lower case and digits and use most of the characters available to
// them; words and paths do neither. The entropy ceiling is the base64 alphabet, so long random
// values are not held to more distinct characters than they can have.
var mixedCharacterClasses = []*jsre.Regexp{
	jsre.MustCompile(`[A-Z]`, ""),
	jsre.MustCompile(`[a-z]`, ""),
	jsre.MustCompile(`\d`, ""),
}

const randomEntropyShare = 0.85
const base64AlphabetSize = 64

var literalWords = jsre.MustCompile(
	`^(?:none|null|undefined|empty|secret|password|passwd|pass|pwd|pw|user|username|token|admin|default|true|false|\d+)$`, "i")
var localHosts = jskit.NewSet("localhost", "127.0.0.1", "0.0.0.0", "[::1]")
var defaultPasswords = jskit.NewSet(
	"postgres",
	"password",
	"root",
	"admin",
	"mysql",
	"mongo",
	"redis",
	"guest",
	"secret",
)
var credentialedUrl = jsre.MustCompile(`^[a-z][a-z0-9+.-]*:\/\/([^:@/\s]+):([^@\s/]+)@(\[[^\]\s]+\]|[^/:?#\s]+)`, "i")

var developmentPassword = jsre.MustCompile(`^(?:test|dev|demo)\w{0,8}$`, "i")
var nonAlphanumericRuns = jsre.MustCompile(`[^A-Z0-9]+`, "")
var digitCharacter = jsre.MustCompile(`\d`, "")
var nonKeyCharacters = jsre.MustCompile(`[^a-z0-9]`, "g")
var whitespaceOrScheme = jsre.MustCompile(`\s|:\/\/`, "")
var hexSecret = jsre.MustCompile(`^[0-9a-f]{32,}$`, "i")

// `JWT_SECRET2` names the same kind of value as `JWT_SECRET`.
func withoutTrailingDigits(word string) string {
	end := len(word)
	// The words come from an upper-cased key split on everything but A-Z and 0-9, so every character is one byte.
	for end > 0 && digitCharacter.Test(word[end-1:end]) {
		end--
	}
	return word[:end]
}

// Well-known development passwords such as postgres or testpass: worth a note, not an exposed
// production secret.

// IsDefaultPassword is isDefaultPassword.
func IsDefaultPassword(value string) bool {
	return defaultPasswords.Has(jskit.ToLowerCase(value)) || developmentPassword.Test(value)
}

// IsSecretKey is isSecretKey.
func IsSecretKey(key string) bool {
	upper := jskit.ToUpperCase(key)
	if publicPrefix.Test(upper) {
		return false
	}
	words := []string{}
	for _, piece := range nonAlphanumericRuns.Split(upper) {
		if word := withoutTrailingDigits(piece); word != "" {
			words = append(words, word)
		}
	}
	last := ""
	if len(words) > 0 {
		last = words[len(words)-1]
	}
	if settingSuffixes.Has(last) {
		return false
	}
	for index, word := range words {
		if secretWords.Has(word) {
			return true
		}
		if index+1 < len(words) && secretWordPairs.Has(word+"_"+words[index+1]) {
			return true
		}
	}
	return false
}

func stripKey(text string) string {
	return nonKeyCharacters.Replace(jskit.ToLowerCase(text), func(*jsre.Match) string { return "" })
}

func isReadableText(value string) bool {
	for _, characterClass := range mixedCharacterClasses {
		if !characterClass.Test(value) {
			return true
		}
	}
	ceiling := math.Log2(math.Min(float64(tsx.UTF16Len(value)), base64AlphabetSize))
	return coreproject.ShannonEntropy(value) < ceiling*randomEntropyShare
}

// A placeholder at any length: the length floor is left to the caller.
func isPlaceholderText(trimmed string, key string) bool {
	if placeholderPattern.Test(trimmed) || literalWords.Test(trimmed) {
		return true
	}
	if readablePlaceholderPattern.Test(trimmed) && isReadableText(trimmed) {
		return true
	}
	// A file path points at a secret stored elsewhere.
	if secretReference.Test(trimmed) || (absolutePathShape.Test(trimmed) && isReadableText(trimmed)) {
		return true
	}
	return key != "" && stripKey(trimmed) == stripKey(key)
}

// IsPlaceholderValue is isPlaceholderValue; key is "" for the TS default.
func IsPlaceholderValue(value string, key string) bool {
	trimmed := jskit.Trim(value)
	return tsx.UTF16Len(trimmed) < minimumSecretLength || isPlaceholderText(trimmed, key)
}

// Templates commonly contain illustrative values. Require substantially more evidence than a secret-like key.
const minimumTemplateSecretLength = 24
const randomTextEntropy = 4.3
const hexEntropy = 3.5

var sampleSequences = []string{"0123456789abcdef", "abcdefghijklmnopqrstuvwxyz", "0123456789"}

func isSequentialSample(value string) bool {
	lower := jskit.ToLowerCase(value)
	for _, sequence := range sampleSequences {
		if lower == "" {
			continue
		}
		start := strings.IndexByte(sequence, lower[0])
		if start < 0 {
			continue
		}
		// A character past ASCII never occurs in a sequence, so a byte comparison gives the answer the UTF-16 one does.
		repeated := strings.Repeat(sequence, (start+len(lower)+len(sequence)-1)/len(sequence))
		if strings.HasPrefix(repeated[start:], lower) {
			return true
		}
	}
	return false
}

// IsStrongTemplateSecret is isStrongTemplateSecret; key is "" for the TS default.
func IsStrongTemplateSecret(value string, key string) bool {
	if tsx.UTF16Len(value) < minimumTemplateSecretLength ||
		whitespaceOrScheme.Test(value) ||
		IsPlaceholderValue(value, key) ||
		isSequentialSample(value) {
		return false
	}
	if hexSecret.Test(value) {
		return coreproject.ShannonEntropy(value) >= hexEntropy
	}
	return coreproject.ShannonEntropy(value) >= randomTextEntropy
}

// UrlCredentialsResult is the `{ local }` of urlCredentials.
type UrlCredentialsResult struct {
	Local bool
}

// UrlCredentials is urlCredentials: { local } for a URL that embeds a non-placeholder password; local is true for
// default credentials on a local host. A password for a remote host is exposed at any length. Nil is `undefined`.
func UrlCredentials(value string, strongOnly bool) *UrlCredentialsResult {
	match := credentialedUrl.Exec(jskit.Trim(value))
	if match == nil {
		return nil
	}
	user, password, host := match.Groups[1], match.Groups[2], match.Groups[3]
	knownDefault := IsDefaultPassword(password)
	localHost := localHosts.Has(jskit.ToLowerCase(host))
	var placeholder bool
	if localHost {
		placeholder = IsPlaceholderValue(password, "")
	} else {
		placeholder = isPlaceholderText(jskit.Trim(password), "")
	}
	if strongOnly {
		if !IsStrongTemplateSecret(password, "") {
			return nil
		}
	} else if !knownDefault && placeholder {
		return nil
	}
	return &UrlCredentialsResult{Local: !strongOnly && localHost && (knownDefault || user == password)}
}

// Finding messages reach SARIF, JSON reports, baselines and the scan cache, so they never carry a
// character of the value itself. Only a recognized provider token shows its public type marker.

// WithheldPrefix is withheldPrefix.
const WithheldPrefix = "…"

// RedactedValueNote is redactedValueNote.
func RedactedValueNote(value string) string {
	marker := coreproject.ProviderTypeMarker(value)
	if marker == nil {
		return strconv.Itoa(tsx.UTF16Len(value)) + " characters"
	}
	return `starts "` + *marker + WithheldPrefix + `"`
}
