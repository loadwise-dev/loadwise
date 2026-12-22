---
section: Added
---

- `loadwise fix --all-findings` (alias `--include-contextual`) offers the fixes of hidden and lower-confidence findings, each with its reason. A finding in a test source, on a reviewed line or with a saved verdict is applied only by `--id` or individual approval. `loadwise fix --id <id>` now finds such a finding, and `--rule <rule-id>` a hidden rule, without the option.
