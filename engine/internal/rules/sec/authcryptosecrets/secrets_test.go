package authcryptosecrets

import "testing"

func TestIsIdentifierLike(t *testing.T) {
	cases := map[string]bool{
		"session_cookie_secret_key_here": true,
		"API-Schlüssel":                  true,
		"session secret":                 true,
		"hunter2":                        false,
		"abc/def":                        true,
		"":                               false,
	}
	for value, expected := range cases {
		if got := isIdentifierLike(value); got != expected {
			t.Errorf("isIdentifierLike(%q) = %v, want %v", value, got, expected)
		}
	}
}

func TestIsFillInPhrase(t *testing.T) {
	if !isFillInPhrase("session secret key here") {
		t.Error("expected a fill-in phrase")
	}
	if isFillInPhrase("here") {
		t.Error("a single word is not a phrase")
	}
}

func TestHasStrongPlaceholder(t *testing.T) {
	cases := map[string]bool{
		"<your-key>":        true,
		"changeme123":       true,
		"my-your-secret":    true,
		"yourSecretValue":   true,
		"a-example-b":       true,
		"abcdefexamplezzz":  false,
		"${SECRET}":         true,
		"sk_live_abcdef123": false,
	}
	for value, expected := range cases {
		if got := hasStrongPlaceholder(value); got != expected {
			t.Errorf("hasStrongPlaceholder(%q) = %v, want %v", value, got, expected)
		}
	}
}

func TestIsPlaceholderEmptyWordsAreVacuouslyPlaceholders(t *testing.T) {
	if !isPlaceholder("!!!!", "") {
		t.Error("a value without words is a placeholder, as `[].every` is true")
	}
	if !isPlaceholder("secret_password", "") {
		t.Error("placeholder words only")
	}
	if isPlaceholder("Zk3pQ9vX2mLw", "") {
		t.Error("random text is not a placeholder")
	}
	if !isPlaceholder("Zk3pQ9vX2mLw", "zk3pq9vx2mlw") {
		t.Error("a value equal to its own name is a placeholder")
	}
}

func TestCharacterClasses(t *testing.T) {
	cases := map[string]int{"abc": 1, "aB": 2, "aB3": 3, "aB3!": 4, "é": 1, "": 0}
	for value, expected := range cases {
		if got := characterClasses(value); got != expected {
			t.Errorf("characterClasses(%q) = %d, want %d", value, got, expected)
		}
	}
}

func TestIsRepeatedCharactersCountsCodePoints(t *testing.T) {
	if !isRepeatedCharacters("ababab") {
		t.Error("two distinct characters")
	}
	if isRepeatedCharacters("abc") {
		t.Error("three distinct characters")
	}
	if isRepeatedCharacters("😀😁😀") {
		// Two code points, so `new Set(value).size` is 2 and this is repeated.
		return
	}
	t.Error("astral characters count once each")
}

func TestHasSecretNameIgnoresPunctuationAndCase(t *testing.T) {
	if !hasSecretName("JWT_SECRET") || !hasSecretName("db.password") || !hasSecretName("clientSecret") {
		t.Error("expected secret names")
	}
	if hasSecretName("secretary") {
		t.Error("only a suffix counts")
	}
}

func TestIsWeakJwtSecret(t *testing.T) {
	cases := map[string]bool{
		"-----BEGIN RSA PRIVATE KEY-----":          false,
		"short":                                    true,
		"Zk3pQ9vX2mLwTt8yHn5RcJd7BfGaUe4S":         false,
		"abcdefghijklmnopqrstuvwxyz0123456789ABCD": true,
		"thisIsMySecretKeyThatIsLongEnough1234567": true,
		"aaaaabbbbbaaaaabbbbbaaaaabbbbbaaaaabbbbb": true,
	}
	for value, expected := range cases {
		if got := isWeakJwtSecret(value); got != expected {
			t.Errorf("isWeakJwtSecret(%q) = %v, want %v", value, got, expected)
		}
	}
}

func TestUrlPasswordPatterns(t *testing.T) {
	match := urlPassword.Exec("postgres://app:p%40ss@db.internal/app")
	if match == nil {
		t.Fatal("expected a match")
	}
	if password, _ := match.Group(1); password != "p%40ss" {
		t.Errorf("password = %q", password)
	}
	if decodedUrlPart("p%40ss") != "p@ss" {
		t.Error("percent escapes are decoded")
	}
	if decodedUrlPart("100%") != "100%" {
		t.Error("a malformed escape is judged as written")
	}
	if templateHeadUrlPassword.Exec("postgres://app:secret@") == nil {
		t.Error("a template head ends at the @")
	}
	if urlPassword.Exec("postgres://app@host/db") != nil {
		t.Error("no password")
	}
}

func TestTemplatePlaceholder(t *testing.T) {
	for _, value := range []string{"{{ db_password }}", "$(DB_PASSWORD)", "%DB_PASSWORD%", "__DB_PASSWORD__"} {
		if !templatePlaceholder.Test(value) {
			t.Errorf("%q is a template placeholder", value)
		}
	}
	if templatePlaceholder.Test("realPassword1") {
		t.Error("not a placeholder")
	}
}

func TestImpactRank(t *testing.T) {
	if impactRank("low") != 0 || impactRank("critical") != 3 || impactRank("") != -1 || impactRank("urgent") != -1 {
		t.Error("impact ranks")
	}
}

func TestParserCallPattern(t *testing.T) {
	match := parserCall.Exec("libxml.XmlDocument.fromString(data, { option })")
	if match == nil {
		t.Fatal("expected a match")
	}
	receiver, _ := match.Group(1)
	method, _ := match.Group(2)
	input, _ := match.Group(3)
	option, _ := match.Group(4)
	if receiver != "libxml" || method != ".XmlDocument.fromString" || input != "data" || option != "option" {
		t.Errorf("groups: %q %q %q %q", receiver, method, input, option)
	}
	if parserCall.Exec("parse(data)") != nil {
		t.Error("a bare call has no receiver")
	}
}

func TestMysql2Release(t *testing.T) {
	if mysql2Release.Exec("3.16.0") == nil || mysql2Release.Exec("3.9.1") == nil {
		t.Error("expected releases")
	}
	if mysql2Release.Exec("3.16.0-beta") != nil || mysql2Release.Exec("2.3.0") != nil {
		t.Error("only plain 3.x releases")
	}
}

func TestSelfSignedOptInNegation(t *testing.T) {
	if !selfSignedOptIn.Test("process.env.PG_SSL_ALLOW_SELF_SIGNED === 'true'") {
		t.Error("opt-in")
	}
	if !negationOrAlternative.Test("!allow || x") {
		t.Error("negation")
	}
	if !loopbackCondition.Test("host === 'localhost'") || loopbackCondition.Test("notlocalhostx") {
		t.Error("loopback needs a word boundary before it")
	}
}
