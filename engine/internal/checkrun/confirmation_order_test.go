package checkrun

import "testing"

// Cases of the TypeScript confirmation-order and exposure-fixes tests.

func TestATypeParameterCastReasonWithdrawsTheConfirmation(t *testing.T) {
	casts := wordedFindings(t, "rel", "reliability", "unchecked-json-cast", map[string]string{
		"main.ts": "export function read<T extends { id: string }>(req: any) { const body = req.body as T; return body.id.trim(); }",
	})
	if len(casts) != 1 || casts[0].ContextualReason == "" || casts[0].Confidence != "" {
		t.Errorf("cast to a type parameter = %+v", casts)
	}
}

func TestACookieThatIsNotASessionOrTokenCookieIsNotReported(t *testing.T) {
	findings := securityFindings(t, "cookie-missing-security-flags", map[string]string{
		"main.ts": "declare const res: any;\nres.cookie('theme', 'x');",
	})
	if len(findings) != 0 {
		t.Errorf("findings = %+v", findings)
	}
}
