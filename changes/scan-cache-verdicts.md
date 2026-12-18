---
section: Fixed
---

The scan cache now depends on the remembered agent verdicts, so saving or forgetting a verdict with `loadwise agent verify --save` or `loadwise agent forget` no longer leaves a cached scan showing the finding with its old tier.
