## What and why

<!-- What does this change, and what problem does it solve? Link the issue or prerequisite PR when applicable. -->

## Checklist

- [ ] `npm run check` passes, and commits are small and focused (one logical change each)
- [ ] Commits include a DCO sign-off (`git commit -s`)
- [ ] The diff covers one cohesive change, with at most two rules in a rule PR
- [ ] A new or extended rule covers every well-known library in its domain and lists them on its rule page; a library is left out only when the check is unsound or cannot apply there, and the page says why
- [ ] Detector and parser changes have small offline tests for both the warning location and a similar safe case
- [ ] Autofix changes have a CLI regression covering runtime behavior, a clean rescan and a byte-identical second fix
- [ ] README and `--help` updated for user-visible changes, and a changelog fragment added as `changes/<slug>.md` (not CHANGELOG.md)
