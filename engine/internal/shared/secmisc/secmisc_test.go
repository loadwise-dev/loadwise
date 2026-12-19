package secmisc

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

func TestPackageKey(t *testing.T) {
	cases := []struct {
		entry model.PackageVersion
		want  string
	}{
		{model.PackageVersion{Name: "left-pad", Version: "1.3.0"}, "left-pad@1.3.0"},
		{model.PackageVersion{Name: "left-pad", Version: "1.3.0", Ecosystem: model.OsvEcosystemNpm}, "left-pad@1.3.0"},
		{model.PackageVersion{Name: "serde", Version: "1.0.0", Ecosystem: model.OsvEcosystemCratesIo}, "crates.io:serde@1.0.0"},
	}
	for _, testCase := range cases {
		if got := PackageKey(testCase.entry); got != testCase.want {
			t.Errorf("PackageKey(%v) = %q, want %q", testCase.entry, got, testCase.want)
		}
	}
}

func TestDefaultCacheDirectoryEndsInLoadwise(t *testing.T) {
	if got := DefaultCacheDirectory(); filepath.Base(got) != "loadwise" {
		t.Errorf("DefaultCacheDirectory() = %q, want a path ending in loadwise", got)
	}
}

func TestSamePathComparesNamesOneByOne(t *testing.T) {
	if !SamePath([]string{"query", "a.b"}, []string{"query", "a.b"}) {
		t.Error("equal paths must match")
	}
	if SamePath([]string{"query", "a.b"}, []string{"query", "a", "b"}) {
		t.Error("`query['a.b']` and `query.a.b` read different properties")
	}
	if SamePath([]string{"query"}, []string{"query", "next"}) {
		t.Error("paths of different length must not match")
	}
}

func TestIsHostHeaderMatchesTheTraceLabels(t *testing.T) {
	matching := []string{
		"req.headers.host", "req.headers['x-forwarded-host']", "request.hostname", "REQ.HOST",
		"req.get('host')", `req.header("X-Forwarded-Host")`, "@HostParam('tenant') tenant", "ctx.host",
	}
	for _, label := range matching {
		if !IsHostHeader(model.Trace{Label: label}) {
			t.Errorf("IsHostHeader(%q) = false, want true", label)
		}
	}
	for _, label := range []string{"req.query.host", "req.body.next", "req.hostnames.x", "req.get('origin')"} {
		if IsHostHeader(model.Trace{Label: label}) {
			t.Errorf("IsHostHeader(%q) = true, want false", label)
		}
	}
}

func TestHopReasonStartsAtTwoHops(t *testing.T) {
	if _, ok := HopReason(model.Trace{Hops: 1}); ok {
		t.Error("one hop has no reason")
	}
	reason, ok := HopReason(model.Trace{Hops: 2})
	if !ok || !strings.HasPrefix(reason, "Reached through two calls;") {
		t.Errorf("HopReason(2 hops) = %q, %v", reason, ok)
	}
}

func TestSyntaxes(t *testing.T) {
	plainKeys := PlainSyntax("organizationId", []string{"invoice", "i"}).FieldKeys.Values()
	wantKeys := []string{"organizationId", "invoice.organizationId", "i.organizationId"}
	if strings.Join(plainKeys, ",") != strings.Join(wantKeys, ",") {
		t.Errorf("PlainSyntax keys = %v, want %v", plainKeys, wantKeys)
	}
	mongo := MongoSyntax("orgId")
	if mongo.And != "$and" || mongo.Or != "$or" || mongo.Equals != "$eq" || !mongo.FieldKeys.Has("orgId") {
		t.Errorf("MongoSyntax = %+v", mongo)
	}
}

func TestScopeMessage(t *testing.T) {
	if got := ScopeMessage("Invoice", "add the filter"); got != "Invoice scope policy: add the filter" {
		t.Errorf("ScopeMessage = %q", got)
	}
}
