package rel

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestResourceFixPreservesEarlierClosures(t *testing.T) {
	const header = "import { open } from 'node:fs/promises';\nconst size = 0;\nasync function read(path) {\n"
	const capture = "  const get = () => size;\n"
	const acquire = "  const handle = await open(path);\n"
	const size = "  const size = (await handle.stat()).size;\n"
	const read = "  return await get();\n}"
	const property = "  const before = path.size;\n"
	const useSize = "  return size;"
	const closeBlock = "\n  } finally {\n    await handle.close();\n  }\n}"
	sourcetest.RunSiteCases(t, "file-handle-not-closed", wrapInFinally, []sourcetest.SiteCase{
		{
			Name: "closure would capture the outer value", File: "read.ts", Target: "open(path)",
			Code: header + capture + acquire + size + read,
		},
		{
			Name: "nested binding pattern", File: "read.ts", Target: "open(path)",
			Code: header + capture + acquire + "  const { data: [, size] } = await handle.read();\n" + read,
		},
		{
			Name: "class captured before acquisition", File: "read.ts", Target: "open(path)",
			Code: header + "  const get = () => new Result();\n" + acquire + "  class Result {}\n" + read,
		},
		{
			Name: "shorthand property captures a binding", File: "read.ts", Target: "open(path)",
			Code: header + "  const get = () => ({ size });\n" + acquire + size + read,
		},
		{
			Name: "property access is not a local reference", File: "read.ts", Target: "open(path)",
			Code:          header + property + acquire + size + useSize + "\n}",
			Want:          header + property + acquire + "  try {\n" + size + useSize + closeBlock,
			RequireReview: true,
		},
		{
			Name: "local read inside try", File: "read.ts", Target: "open(path)",
			Code:          header + acquire + size + useSize + "\n}",
			Want:          header + acquire + "  try {\n" + size + useSize + closeBlock,
			RequireReview: true,
		},
	})
}
