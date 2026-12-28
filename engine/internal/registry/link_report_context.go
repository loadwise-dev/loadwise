package registry

// Every analyzer reads its report context from the request rules, so single-unit builds link them too.
import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
