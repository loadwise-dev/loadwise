---
section: Changed
---

`loadwise-reviewed` comments work in more places: `{/* ... */}` between JSX children, `//` or `/* */` inside a JSX opening tag, and `<!-- ... -->` in templates for every checker. A `//` line between JSX children no longer dismisses a finding, because users see it as text; Loadwise prints a warning for it.
