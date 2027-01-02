package secfiles

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestSharedComposeKeyProof(t *testing.T) {
	const value = "Zq8vK2mN7pR4tW9xY3bC6dF1gH5jL0sA"
	const kept = "    restart: always\n    environment:\n"
	cases := []struct {
		name, file, key, value, service string
		proven                          bool
	}{
		{"signing key", "docker-compose.yml", "AUTH_SECRET", value, kept, true},
		{"prefixed encryption key", "deploy/compose.yaml", "APP_ENCRYPTION_KEY", value, kept, true},
		{"framework key", "docker-compose.yml", "SECRET_KEY", value, kept, true},
		{"vendor credential", "docker-compose.yml", "STRIPE_SECRET_KEY", value, kept, false},
		{"service that is not kept running", "docker-compose.yml", "AUTH_SECRET", value, "    environment:\n", false},
		{"development service", "docker-compose.yml", "AUTH_SECRET", value, kept + "      NODE_ENV: development\n", false},
		{"value that says it is throwaway", "docker-compose.yml", "AUTH_SECRET", "my-local-" + value, kept, false},
		{"third party token", "docker-compose.yml", "SLACK_BOT_TOKEN", value, kept, false},
		{"partly from the environment", "docker-compose.yml", "JWT_SECRET", "${PREFIX}" + value, kept, false},
	}
	for _, test := range cases {
		text := "services:\n  web:\n    image: web\n" + test.service + "      " + test.key + ": " + test.value + "\n"
		proven := false
		for _, finding := range CheckCompose(text, test.file) {
			proven = proven || finding.String("confidenceReason") == evidence.SharedComposeKey
		}
		if proven != test.proven {
			t.Errorf("%s: proven = %v, want %v", test.name, proven, test.proven)
		}
	}
}

func TestProofIsWithdrawnOutsideDeployments(t *testing.T) {
	for file, want := range map[string]string{
		"Dockerfile":                            "confirmed",
		"deploy/production/docker-compose.yml":  "confirmed",
		"packages/latest/Dockerfile":            "confirmed",
		"docker/dev-gateway/Dockerfile":         "",
		"development/docker-compose.yml":        "",
		"scripts/benchmarks/docker-compose.yml": "",
		"docker/testing/compose.yml":            "",
		"examples/api/Dockerfile":               "",
	} {
		finding := rule.EmptyFinding().Set("confidence", "confirmed").Set("confidenceReason", "proof")
		if got := provenWhereDeployed([]*rule.Finding{finding}, file)[0].String("confidence"); got != want {
			t.Errorf("%s: confidence = %q, want %q", file, got, want)
		}
	}
}
