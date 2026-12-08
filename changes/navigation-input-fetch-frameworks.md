---
section: Changed
---

Performance rule `frontend-navigation-without-link` now also checks Solid (`useNavigate` from `@solidjs/router`, with its `A` link left alone) and Preact (`route()` from `preact-router`, and `route()` from `useLocation()` in `preact-iso`), and its fix suggestion names the link of the router in use. `react-unthrottled-input-fetch` now also checks React Native `TextInput` `onChangeText` and `onChange` handlers that call `fetch()` on every keystroke.
