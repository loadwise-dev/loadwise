package filesindex

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

const (
	sampleStrongValue = "Zq8vK2mN7pR4tW9xY3bC6dF1gH5jL0sA"
	samplePemKey      = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj\nMzEfYyjiWA4R4/M2bS1GB4t7NXp98C3SC6dVMvDuictGeurT8jNbvJZHtCSuYEvu\n-----END PRIVATE KEY-----\n"
)

// The expected JSON is the output of the compiled JavaScript checkSecrets and checkGithubActions for the same input.
func TestCheckSecretsTemplateSamplesAndLocalhostKeys(t *testing.T) {
	cases := []struct {
		name     string
		file     string
		text     string
		expected string
	}{
		{
			"app-generated key in .env.example", ".env.example",
			"AUTH_SECRET=" + sampleStrongValue + "\nAPI_TOKEN=" + sampleStrongValue + "\n",
			`[{"ruleId":"committed-secret","line":1,"column":1,"contextualReason":"Sample value in an example env file that each install replaces.","message":"Tracked env file holds a value for \"AUTH_SECRET\" (32 characters)."},{"ruleId":"committed-secret","line":2,"column":1,"message":"Tracked env file holds a value for \"API_TOKEN\" (32 characters)."}]`,
		},
		{
			"value under an example-only comment", ".env.example",
			"# example only\nOTHER=1\nAPI_TOKEN=" + sampleStrongValue + "\n\nDB_PASSWORD=" + sampleStrongValue + "\n",
			`[{"ruleId":"committed-secret","line":3,"column":1,"contextualReason":"Sample value in an example env file that each install replaces.","message":"Tracked env file holds a value for \"API_TOKEN\" (32 characters)."},{"ruleId":"committed-secret","line":5,"column":1,"message":"Tracked env file holds a value for \"DB_PASSWORD\" (32 characters)."}]`,
		},
		{
			".env.example.development template", ".env.example.development",
			"API_TOKEN=" + sampleStrongValue + "\nAUTH_SECRET=" + sampleStrongValue + "\n",
			`[{"ruleId":"committed-secret","line":1,"column":1,"message":"Tracked env file holds a value for \"API_TOKEN\" (32 characters)."},{"ruleId":"committed-secret","line":2,"column":1,"contextualReason":"Sample value in an example env file that each install replaces.","message":"Tracked env file holds a value for \"AUTH_SECRET\" (32 characters)."}]`,
		},
		{
			"AUTH_SECRET in a non-template .env", ".env",
			"AUTH_SECRET=" + sampleStrongValue + "\n",
			`[{"ruleId":"committed-secret","line":1,"column":1,"message":"Tracked env file holds a value for \"AUTH_SECRET\" (32 characters)."}]`,
		},
		{
			"localhost.key private key", "certs/localhost.key", samplePemKey,
			`[{"ruleId":"committed-secret","contextualReason":"Private key of a localhost development certificate.","line":1,"column":1,"message":"A private key block is stored in a project file."}]`,
		},
		{
			"localhost-key.pem private key", "localhost-key.pem", samplePemKey,
			`[{"ruleId":"committed-secret","contextualReason":"Private key of a localhost development certificate.","line":1,"column":1,"message":"A private key block is stored in a project file."}]`,
		},
		{
			"server.key private key", "certs/server.key", samplePemKey,
			`[{"ruleId":"committed-secret","line":1,"column":1,"message":"A private key block is stored in a project file."}]`,
		},
	}
	for _, testCase := range cases {
		if actual := findingsJSON(CheckSecrets(testCase.file, testCase.text, nil)); actual != testCase.expected {
			t.Errorf("%s:\nwant %s\ngot  %s", testCase.name, testCase.expected, actual)
		}
	}
}

func TestCheckGithubActionsSameOwnerReasonOnlyOnTag(t *testing.T) {
	repository := &model.WorkflowRepository{RunsWorkflows: true, LockedRefs: jskit.NewSet[string](), Owner: "acme"}
	cases := []struct {
		name     string
		text     string
		expected string
	}{
		{
			"own action on a branch", issueWorkflowHead + "      - uses: acme/action@main\n",
			`[{"ruleId":"github-actions-unpinned-action","line":6,"column":15,"message":"Third-party action \"acme/action@main\" runs from the mutable branch \"main\", so whoever controls acme can change the code it runs. Pin it to a full commit SHA and keep the version in a comment."}]`,
		},
		{
			"own action on a tag", issueWorkflowHead + "      - uses: acme/action@v1\n",
			`[{"ruleId":"github-actions-unpinned-action","line":6,"column":15,"message":"Third-party action \"acme/action@v1\" runs from the mutable tag \"v1\", so whoever controls acme can change the code it runs. Pin it to a full commit SHA and keep the version in a comment.","contextualReason":"The action is maintained by the repository's own owner."}]`,
		},
	}
	for _, testCase := range cases {
		actual := findingsJSON(CheckGithubActions(".github/workflows/triage.yml", testCase.text, repository))
		if actual != testCase.expected {
			t.Errorf("%s:\nwant %s\ngot  %s", testCase.name, testCase.expected, actual)
		}
	}
}

func normalizeJSON(raw []byte) string {
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return string(raw)
	}
	return compact.String()
}

// findingsJSON encodes without HTML escaping, as JSON.stringify writes.
func findingsJSON(findings []model.FileFinding) string {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(findings); err != nil {
		return err.Error()
	}
	return normalizeJSON(encoded.Bytes())
}
