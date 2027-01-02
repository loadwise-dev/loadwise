package filesnginx

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestLegacyTlsIsProven(t *testing.T) {
	findings := CheckWebServerConfig("server {\n  ssl_protocols TLSv1 TLSv1.2;\n}\n")
	if len(findings) != 1 || findings[0].String("confidenceReason") != evidence.LegacyProtocolAllowed {
		t.Fatalf("want one proven legacy protocol, got %d findings", len(findings))
	}
}
