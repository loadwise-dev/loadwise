package engine

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"

// WithoutBaseURL turns a config's `baseUrl` into the `paths` entries TypeScript 6 resolves it as, for a scan kind that
// builds its own programs: typescript-go no longer resolves through `baseUrl`.
func WithoutBaseURL(options *core.CompilerOptions) {
	(&programHost{}).withoutBaseUrl(options)
}
