---
section: Fixed
---

`secret-in-url-query` reads the file name of a file-based route handler (a Next.js, Remix or SvelteKit `loader`, `action` or `GET`/`POST` export, such as Remix `invite-accept.tsx`), along with the handler name and route path, to tell what a `token` parameter is for. Requests to the Meta Graph API (`graph.facebook.com`, `graph.instagram.com`, `graph.threads.net`) get the third-party-key advice, since those APIs document their key in the query string.
