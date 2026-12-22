package diagnostics

// The syntax failures of files Loadwise refuses to analyze (internal/parser/loadwise_limits.go). Their codes lie
// outside the compiler's own range.
var (
	LoadwiseNestingTooDeep = &Message{code: 100001, category: CategoryError, key: "Loadwise_nesting_too_deep_100001", text: "The code is nested more than {0} levels deep, so Loadwise did not analyze the file."}
	LoadwiseSourceTooLarge = &Message{code: 100002, category: CategoryError, key: "Loadwise_source_too_large_100002", text: "The file is larger than {0} MB, so Loadwise did not analyze it."}
	LoadwiseParserFailed   = &Message{code: 100003, category: CategoryError, key: "Loadwise_parser_failed_100003", text: "The parser failed on this file ({0}), so Loadwise did not analyze it."}
)
