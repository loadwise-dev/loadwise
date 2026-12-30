package source

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestCallbackWrapCannotCatchAnUnawaitedReturn(t *testing.T) {
	sourcetest.RunSiteCases(t, "async-callback-unhandled-rejection", asyncCallbackFix, []sourcetest.SiteCase{
		{
			Name: "CRLF wrapper", File: "timer.ts", Target: "async",
			Code: "setTimeout(async () => {\r\n  await load();\r\n  await save();\r\n}, 1);\r\n",
			Want: "setTimeout(async () => {\r\n  try {\r\n    await load();\r\n    await save();\r\n" +
				"  } catch (error) {\r\n    globalThis.console.error(error);\r\n  }\r\n}, 1);\r\n",
			RequireReview: true,
		},
		{
			Name: "rejected recovery", File: "timer.ts", Target: "async",
			Code: `setTimeout(async () => {
  try { await load() } catch (error) { return Promise.reject(error) }
}, 1);
`,
		},
		{
			Name: "earlier return", File: "timer.ts", Target: "async",
			Code: `setTimeout(async () => {
  if (retry) return load();
  await send();
}, 1);
`,
		},
		{
			Name: "returned promise binding", File: "timer.ts", Target: "async",
			Code: `setTimeout(async () => {
  const work = load();
  if (retry) return work;
  await work;
}, 1);
`,
		},
		{
			Name: "awaited return and nested function", File: "timer.ts", Target: "async",
			Code: `setTimeout(async () => {
  function retry() { return load(); }
  if (disabled) return false;
  return await retry();
}, 1);
`,
			Want: `setTimeout(async () => {
  try {
    function retry() { return load(); }
    if (disabled) return false;
    return await retry();
  } catch (error) {
    globalThis.console.error(error);
  }
}, 1);
`,
			RequireReview: true,
		},
	})
}
