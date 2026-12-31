package lwconfig

import "slices"

// RecognizedCommands are the command names and top-level options of `loadwise`, recognizedCommands of
// lib/shared/check-options.ts, in its order.
func RecognizedCommands() []string { return slices.Clone(recognizedCommands) }
