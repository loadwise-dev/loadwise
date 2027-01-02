package queryloopsrequest

import "testing"

func TestDeadlineProofForConfiguredOriginWithTrailingSlashRemoved(t *testing.T) {
	const setup = `export async function load(path: string) {
  const baseUrl = process.env.PARTNERS_API_URL;
  const apiKey = process.env.PARTNERS_API_KEY;
  if (!baseUrl || !apiKey) throw new Error("missing configuration");
  const headers = { "x-api-key": apiKey };
`
	const normalized = "`${baseUrl.replace(/\\/$/, '')}${path}`"
	const positive = setup + `  const response = await fetch(` + normalized + `, { headers, cache: "no-store" });
  return response.json();
}`
	const controls = setup + `  const localUrl = "/local/";
  await fetch(` + normalized + `, { headers, signal: AbortSignal.timeout(500) });
  await fetch(` + "`${localUrl.replace(/\\/$/, '')}${path}`" + `, { headers });
  await fetch(` + "`${path.replace(/\\/$/, '')}/info`" + `, { headers });
  await fetch(` + "`${baseUrl.replace(/\\/$/, '/other')}${path}`" + `, { headers });
  await fetch(` + "`${baseUrl.replace(/^.*$/, '')}${path}`" + `, { headers });
  await fetch(` + "`${baseUrl.replace('/', '')}${path}`" + `, { headers });
  await fetch(` + "`${baseUrl.trim()}${path}`" + `, { headers });
}`
	for _, proofOnly := range []bool{false, true} {
		if got := confirmedURLsForMode(t, positive, proofOnly); len(got) != 1 {
			t.Errorf("proofOnly=%v: expected one awaited configured request, got %q", proofOnly, got)
		}
		if got := confirmedURLsForMode(t, controls, proofOnly); len(got) != 0 {
			t.Errorf("proofOnly=%v: unexpected confirmations %q", proofOnly, got)
		}
	}
}
