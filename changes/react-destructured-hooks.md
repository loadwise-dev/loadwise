---
section: Fixed
---

Rules that look for a framework's hooks and helpers recognize the ones destructured from a whole-module import, as in `const { useState } = React`. `react-effect-sets-state-every-render` also reports an updater that returns a type-asserted value.
