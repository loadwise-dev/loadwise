// The module path sits below typescript-go's so that these packages may import its internal packages. The module is
// never published; it is built into the loadwise-engine binary only.
module github.com/microsoft/typescript-go/loadwise

go 1.26

require (
	github.com/dlclark/regexp2 v1.12.0
	github.com/microsoft/typescript-go v0.0.0
)

require (
	github.com/go-json-experiment/json v0.0.0-20260623181947-01eb4420fa68 // indirect
	github.com/klauspost/cpuid/v2 v2.2.10 // indirect
	github.com/zeebo/xxh3 v1.1.0 // indirect
	golang.org/x/sync v0.21.0 // indirect
	golang.org/x/sys v0.46.0 // indirect
	golang.org/x/text v0.38.0 // indirect
)

replace github.com/microsoft/typescript-go => ./.typescript-go
