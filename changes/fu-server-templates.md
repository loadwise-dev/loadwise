---
section: Fixed
---

- Security rule `template-raw-html-binding` now reads Pug templates with Windows line endings, attribute lists that span several lines, block expansion (`li: a!= value`), and `!{…}` in `script.` text blocks and buffered `//` comments, and reports `!= body` in `.pug` files, where Pug has no `body` layout local.
- Handlebars and Nunjucks tags are now read in order: tag-shaped text inside a comment, a Nunjucks `{% %}` statement or a quoted helper argument is no longer reported, a quoted `}}` no longer ends a tag early, and a `{{{{raw}}}}` opener inside a Handlebars comment no longer hides later output.
- Oversized or unreadable server templates are reported as skipped with "Template" instead of "Component" in the note.
- The Handlebars reader now keeps nested raw-block text literal, and the Pug reader follows nested block expansions without growing the call stack. Pug benchmark markers now require a comment at the start of a line.
