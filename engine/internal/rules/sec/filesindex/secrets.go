// Port of lib/security/files/secrets.ts.
//
// committed-secret: credentials in tracked files. Messages name the key and, for a recognized provider token, its
// public type marker; never a character of any other value.
package filesindex

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposuremass"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesci"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const committedSecretRule = "committed-secret"

var (
	// templateEnvSuffix: `.env.example` and also `.env.example.development`, a template for one environment.
	templateEnvSuffix = jsre.MustCompile(`\.(?:example|sample|template|dist)(?:\.[a-z]+)?$`, "i")
	// appGeneratedSecretKey: secrets the application generates for itself; a template ships a sample that every
	// install replaces.
	appGeneratedSecretKey = jsre.MustCompile(`^(?:(?:[A-Z0-9]+_)?ENCRYPTION_(?:KEY|SECRET)|(?:BETTER_|NEXT)?AUTH_SECRET|(?:JWT|SESSION|COOKIE|APP)_SECRET|SECRET_KEY_BASE|KEY_VAULTS_SECRET)$`, "i")
	sampleValueComment    = jsre.MustCompile(`\b(?:sample|example|placeholder|dummy|(?:change|replace) (?:this|me|it)|never (?:be )?used? (?:in|for) production|not for production|(?:for )?(?:local )?(?:development|dev) only)\b`, "i")
	// localhostCertificateName: a key for a localhost certificate serves the local dev server only.
	localhostCertificateName = jsre.MustCompile(`^localhost(?:[._-][\w.-]*)?\.(?:pem|key)$`, "i")
	// testEnvironmentName: non-source environment filenames, mocks and fakes also use these markers.
	testEnvironmentName = jsre.MustCompile(`(?:^|[._-])(?:test|tests|mock|fake|e2e|emulated)(?:[._-]|$)`, "i")
	// developmentEnvironment: a file that declares itself a local or test environment holds that environment's values.
	developmentEnvironment = jsre.MustCompile(`^[^\S\r\n\u2028\u2029]*(?:export\s+)?NODE_ENV\s*=\s*["']?(?:local|development|dev|test)["']?\s*(?:#.*)?$`, "im")
	envLine                = jsre.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][\w.]*)\s*=(.*)$`, "")
	firebaseClientConfig   = jsre.MustCompile(`^(?:VITE|NEXT_PUBLIC|REACT_APP|PUBLIC)_(?:APP_)?FIREBASE_CONFIG$`, "")
	// privateKeyBlock: a header alone appears in code that parses keys; a base64 body after it is a real key. An
	// OpenPGP block can put armor headers (`Version: ...`) and a blank line before its body.
	privateKeyBlock = jsre.MustCompile(`-----BEGIN (?:[A-Z]+ )*PRIVATE KEY(?: BLOCK)?-----(?:\\r|\\n|\s)*(?:[A-Za-z-]+: [^\n]*\n(?:\\r|\\n|\s)*)*[A-Za-z0-9+/=]{40,}`, "g")
	commentedValue  = jsre.MustCompile(`\s#`, "")
	firebaseAppId   = jsre.MustCompile(`^1:\d+:web:[a-f0-9]+$`, "i")
	firebaseProject = jsre.MustCompile(`^[a-z0-9-]+$`, "")
)

const (
	localCredentialsReason     = "Default credentials for a local service."
	testEnvReason              = "Test environment file."
	developmentEnvReason       = "Local development environment file."
	firebaseWebReason          = "Firebase Web client configuration. Verify the key is restricted to Firebase services."
	templateSampleReason       = "Sample value in an example env file that each install replaces."
	localhostCertificateReason = "Private key of a localhost development certificate."
)

// TokenSearchPattern is tokenSearchPattern of secrets.ts: the shared provider formats as ERE for `git grep`, which
// only has to find candidate files; the patterns decide.
var TokenSearchPattern = tokenSearchPattern()

func tokenSearchPattern() string {
	parts := []string{"-----BEGIN [A-Z ]*PRIVATE KEY( BLOCK)?-----"}
	for _, format := range coreproject.ProviderCredentialFormats() {
		parts = append(parts, format.Body)
	}
	return strings.Join(parts, "|")
}

// tokenFindings: firebaseKey is nil when undefined.
func tokenFindings(line string, lineNumber int, nearby func() string, confirmable bool, firebaseKey *string) []*rule.Finding {
	// Most lines hold no provider marker; one combined test spares them a scan per format.
	if !coreproject.ProviderCredentialMarker().Test(line) {
		return []*rule.Finding{}
	}
	found := []*rule.Finding{}
	source := secmisc.NewUnitText(line)
	for _, format := range coreproject.ProviderCredentialFormats() {
		for _, match := range format.Pattern.All(line) {
			token := match.Groups[0]
			if format.IsPlaceholder(token) || !format.HasContext(nearby) {
				continue
			}
			marker := ""
			if markerMatch := format.MarkerPattern.Exec(token); markerMatch != nil {
				marker = markerMatch.Groups[0]
			}
			finding := rule.EmptyFinding().Set("line", lineNumber).Set("column", source.UnitOffset(0, match.Index)+1).
				Set("message", format.Label+" ("+marker+filesci.WithheldPrefix+") is stored in a project file.")
			if format.Label == coreproject.GoogleApiKeyLabel && firebaseKey != nil && token == *firebaseKey {
				finding.Set("contextualReason", firebaseWebReason)
			} else if confirmable && format.Confirmable {
				finding.Set("confidence", "confirmed").Set("confidenceReason", exposuremass.ProviderTokenEvidence)
			}
			found = append(found, finding)
		}
	}
	return found
}

// privateKeyFindings: the body follows the header on later lines, so this reads the whole text. The line number runs
// forward from the previous match, so many blocks do not rescan the text from its start.
func privateKeyFindings(text string, confirmable bool) []*rule.Finding {
	line := 1
	lineStart := 0
	scanned := 0
	findings := []*rule.Finding{}
	for _, match := range privateKeyBlock.All(text) {
		// A body that ends in "..." is an excerpt shown in documentation, not a usable key.
		if strings.HasPrefix(text[match.End():], "...") {
			continue
		}
		for index := indexFrom(text, '\n', scanned); index != -1 && index < match.Index; index = indexFrom(text, '\n', index+1) {
			line++
			lineStart = index + 1
		}
		scanned = match.Index
		// The text before the block on its line holds the name it is bound to, such as `const keyPlaceholder = "`;
		// other keys on that line (`{ stakeholder: 0, privateKey: "`) say nothing about the block.
		bindingName := coreproject.BindingNameBefore(text[lineStart:match.Index])
		confirmed := confirmable &&
			coreproject.IsCompletePrivateKeyAt(text[match.Index:], 0) &&
			!(bindingName != nil && *bindingName != "" && coreproject.IsPlaceholderBindingName(*bindingName))
		finding := rule.EmptyFinding().Set("line", line).Set("column", tsx.UTF16Len(text[lineStart:match.Index])+1).
			Set("message", "A private key block is stored in a project file.")
		if confirmed {
			finding.Set("confidence", "confirmed").Set("confidenceReason", exposuremass.CompletePrivateKeyEvidence)
		}
		findings = append(findings, finding)
	}
	return findings
}

// indexFrom is text.indexOf(character, from) for an ASCII character.
func indexFrom(text string, character byte, from int) int {
	if from >= len(text) {
		return -1
	}
	index := strings.IndexByte(text[from:], character)
	if index == -1 {
		return -1
	}
	return from + index
}

func unquote(rawValue string) string {
	trimmed := jskit.Trim(rawValue)
	if trimmed != "" && (trimmed[0] == '"' || trimmed[0] == '\'') {
		quote := trimmed[0]
		value := make([]byte, 0, len(trimmed))
		for index := 1; index < len(trimmed); index++ {
			if trimmed[index] == quote {
				break
			}
			if trimmed[index] == '\\' && index+1 < len(trimmed) && (trimmed[index+1] == quote || trimmed[index+1] == '\\') {
				index++
			}
			value = append(value, trimmed[index])
		}
		return string(value)
	}
	return jskit.TrimEnd(commentedValue.Split(trimmed)[0])
}

// firebaseBrowserApiKey returns the API key of a Firebase Web client configuration, nil when the line holds none.
func firebaseBrowserApiKey(line string) *string {
	entry := envLine.Exec(line)
	if entry == nil || !firebaseClientConfig.Test(entry.Groups[1]) {
		return nil
	}
	parsed, err := jskit.JSONParse(unquote(entry.Groups[2]))
	if err != nil {
		return nil
	}
	config, isMap := parsed.(*jskit.Map[string, any])
	if !isMap || !system.IsRecord(config) {
		return nil
	}
	apiKey, hasApiKey := config.Get("apiKey")
	appId, hasAppId := config.Get("appId")
	authDomain, _ := config.Get("authDomain")
	projectId, hasProjectId := config.Get("projectId")
	apiKeyText, apiKeyIsString := apiKey.(string)
	appIdText, appIdIsString := appId.(string)
	if !hasApiKey || !apiKeyIsString || !hasAppId || !appIdIsString || !firebaseAppId.Test(appIdText) {
		return nil
	}
	projectIdText, projectIdIsString := projectId.(string)
	if !hasProjectId || !projectIdIsString || !firebaseProject.Test(projectIdText) {
		return nil
	}
	if authDomain != projectIdText+".firebaseapp.com" && authDomain != projectIdText+".web.app" {
		return nil
	}
	first := strings.Index(line, apiKeyText)
	if first != -1 && first == strings.LastIndex(line, apiKeyText) {
		return &apiKeyText
	}
	return nil
}

// paragraphComments reads the comment block of an entry's paragraph: comment lines above it, through other entries, up
// to a blank line. The entries are asked for in line order, so the lines are read once: a paragraph can be the file.
type paragraphComments struct {
	lines []string
	// next is the first line that is not read yet; callSample says whether a comment of the paragraph that reaches it
	// calls the values a sample.
	next       int
	callSample bool
}

// callSampleAbove tests the comments one by one: sampleValueComment cannot match across a line break.
func (comments *paragraphComments) callSampleAbove(index int) bool {
	for ; comments.next < index; comments.next++ {
		line := jskit.TrimStart(comments.lines[comments.next])
		if line == "" {
			comments.callSample = false
		} else if strings.HasPrefix(line, "#") && !comments.callSample {
			comments.callSample = sampleValueComment.Test(line)
		}
	}
	return comments.callSample
}

// templateSampleEntry: in a template, an app-generated secret or a value its comment calls a sample is replaced on
// every install.
func templateSampleEntry(key string, comments *paragraphComments, index int) bool {
	return appGeneratedSecretKey.Test(key) || comments.callSampleAbove(index)
}

// envEntryFinding: fileReason is "" when undefined.
func envEntryFinding(comments *paragraphComments, index int, fileReason string, template bool) *rule.Finding {
	line := comments.lines[index]
	lineNumber := index + 1
	match := envLine.Exec(line)
	if match == nil {
		return nil
	}
	key := match.Groups[1]
	value := unquote(match.Groups[2])
	credentials := filesci.UrlCredentials(value, template)
	isDefault := (credentials != nil && credentials.Local) || filesci.IsDefaultPassword(value)
	sample := template && !isDefault && templateSampleEntry(key, comments, index)
	contextualReason := fileReason
	if isDefault {
		contextualReason = localCredentialsReason
	} else if sample {
		contextualReason = templateSampleReason
	}
	base := func() *rule.Finding {
		finding := rule.EmptyFinding().Set("line", lineNumber).Set("column", 1)
		return finding.SetIf(contextualReason != "", "contextualReason", contextualReason)
	}
	if credentials != nil {
		return base().Set("message", `Tracked env file embeds credentials in "`+key+`" (`+filesci.RedactedValueNote(value)+`).`)
	}
	if !filesci.IsSecretKey(key) {
		return nil
	}
	if template {
		if !filesci.IsStrongTemplateSecret(value, key) {
			return nil
		}
	} else if filesci.IsPlaceholderValue(value, key) {
		return nil
	}
	return base().Set("message", `Tracked env file holds a value for "`+key+`" (`+filesci.RedactedValueNote(value)+`).`)
}

func fileContextReason(baseName string, text string, readsEntries bool) string {
	if sharedmisc.TestPathKindOf(baseName) != sharedmisc.TestPathNone || testEnvironmentName.Test(baseName) {
		return testEnvReason
	}
	if readsEntries && developmentEnvironment.Test(text) {
		return developmentEnvReason
	}
	return ""
}

func init() {
	rule.RegisterDirect(rule.Direct{Entry: "checkSecrets", Checker: "sec", Unit: filesIndexUnit, Run: replayCheckSecrets})
}

func replayCheckSecrets(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, err := directTargetText(call)
	if err != nil {
		return nil, err
	}
	file, err := directFileArgument(call)
	if err != nil {
		return nil, err
	}
	var samplePath string
	found, err := directArgument(call, "samplePath", &samplePath)
	if err != nil {
		return nil, err
	}
	if !found {
		return CheckSecrets(file, text, nil), nil
	}
	return CheckSecrets(file, text, &samplePath), nil
}

// CheckSecrets is checkSecrets of secrets.ts. samplePath is nil when undefined, which defaults to `file`.
//
// Provider-format tokens stay at default level in test and dev files: leaked live credentials are common there. A
// Firebase Web configuration can identify its client key, whose API restrictions still need review. Env templates
// only flag provider tokens and strong generic credentials. samplePath is the file's repository-relative path (see
// sample-credential-path.ts).
func CheckSecrets(file string, text string, samplePath *string) []model.FileFinding {
	sample := file
	if samplePath != nil {
		sample = *samplePath
	}
	baseName := file[strings.LastIndex(file, "/")+1:]
	readsEntries := filesci.IsEnvFileName(baseName)
	template := readsEntries && templateEnvSuffix.Test(baseName)
	fileReason := fileContextReason(baseName, text, readsEntries && !template)
	// A credential in an example, demo, test or fixture file is still reported but not confirmed.
	confirmable := !coreproject.IsSampleCredentialPath(sample)
	localhostCertificate := localhostCertificateName.Test(baseName)
	keyReason := fileReason
	if keyReason == "" && localhostCertificate {
		keyReason = localhostCertificateReason
	}
	findings := []*rule.Finding{}
	for _, finding := range privateKeyFindings(text, confirmable && !localhostCertificate) {
		keyBlock := rule.EmptyFinding()
		keyBlock.SetIf(keyReason != "", "contextualReason", keyReason)
		keyBlock.Assign(&finding.Object)
		findings = append(findings, keyBlock)
	}
	lines := lineBreak.Split(text)
	comments := &paragraphComments{lines: lines}
	for index, line := range lines {
		var firebaseKey *string
		if readsEntries && !template && strings.Contains(line, "AIza") {
			firebaseKey = firebaseBrowserApiKey(line)
		}
		tokens := tokenFindings(line, index+1, func() string { return coreproject.LinesAround(lines, index) }, confirmable, firebaseKey)
		if len(tokens) > 0 {
			findings = append(findings, tokens...)
			continue
		}
		if !readsEntries {
			continue
		}
		if entry := envEntryFinding(comments, index, fileReason, template); entry != nil {
			findings = append(findings, entry)
		}
	}
	result := make([]model.FileFinding, 0, len(findings))
	for _, finding := range findings {
		withRule := rule.EmptyFinding().Set("ruleId", committedSecretRule)
		withRule.Assign(&finding.Object)
		result = append(result, withRule)
	}
	return result
}
