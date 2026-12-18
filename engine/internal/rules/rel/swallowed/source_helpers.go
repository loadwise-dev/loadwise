package swallowed

import "regexp"

// TODO(shared): mirrors lib/reliability/source-helpers.ts; move to its helper unit.

var vendoredFolder = regexp.MustCompile(`(?i)(?:^|/)(?:vendors?|vendored|third[-_]party|assets|compiled)/`)
