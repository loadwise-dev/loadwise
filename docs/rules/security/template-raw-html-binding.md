---
id: template-raw-html-binding
title: template-raw-html-binding
description: "A Vue, Svelte or server-side template inserts a dynamic value as raw HTML."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

Reviews Vue `v-html` and Svelte `{@html}` expressions through the component markup tokenizer. Escaped text interpolation, literal strings, and direct single-argument calls to the supported imported DOMPurify sanitizer stay quiet when the binding can be established. Unknown values are contextual. Components and templates larger than 1 MiB, and Vue templates that use an unsupported preprocessor and contain `v-html`, are reported as skipped coverage. A preprocessed template without `v-html` has nothing to review and is not skipped. For a selected file where this rule is enabled, these skips make the Security report incomplete. `loadwise sec` and `loadwise check` exit with code 2 even when no findings are reported.

Server-side templates are checked by file extension for each engine's unescaped output marker:

| Engine                                   | Files                 | Reported marker                       |
| ---------------------------------------- | --------------------- | ------------------------------------- |
| ejs                                      | `.ejs`                | `<%- value %>`                        |
| eta                                      | `.eta`                | `<%~ value %>`                        |
| Handlebars (`hbs`, `express-handlebars`) | `.hbs`, `.handlebars` | `{{{value}}}`, `{{& value}}`          |
| Mustache                                 | `.mustache`           | `{{{value}}}`, `{{& value}}`          |
| Nunjucks                                 | `.njk`, `.nunjucks`   | `{{ value \| safe }}`                 |
| Pug                                      | `.pug`, `.jade`       | `tag!= value`, `!= value`, `!{value}` |

These findings are contextual too. Layout and partial output stays quiet: `body`, `content`, `it.body` and `locals.body` (in `.pug` files only `content`, since Pug has no `body` layout local), `include`, `includeAsync`, `includeFile`, `partial`, `block` and `defineContent` calls, and express-handlebars `_sections.*`. So do string literals, calls to `sanitize`, `sanitizeHtml`, `xss` or `filterXSS` (including `DOMPurify.sanitize`), a Nunjucks `sanitize` or built-in `escape` (`e`) filter anywhere before `safe`, comments, Nunjucks `{% %}` statement bodies, and Handlebars and Nunjucks raw blocks. Handlebars and Nunjucks tags are read in order the way the engines lex them, so tag-shaped text in a comment or a quoted helper argument is not output, and a quoted `}}` does not end a tag. Handlebars raw blocks can contain nested raw delimiters. The outer close must match a simple helper name when the reader can identify one. Pug attribute lists may span several lines, and nested block expansions (`li: span: a!= value`) are followed. Pug interpolates `!{value}` in the text of `tag.` blocks and in indented lines below a buffered `//` comment. It leaves the comment header, `//-` comments, `-` code blocks and `:filter` bodies literal. Mustache has no helpers, so in `.mustache` files only `{{{body}}}` stays quiet and every other raw tag is reported.

Left out: templates with a plain `.html` extension (the engine can't be told from the file), ejs custom delimiters, Mustache text after a set-delimiter tag, Pug unescaped attributes (`attr!=value`) and inline `#[tag!= value]` tags, and Nunjucks `{% autoescape false %}` blocks: Nunjucks has no `autoescape` tag (it is a Jinja feature), and [`template-autoescape-disabled`](/rules/security/template-autoescape-disabled) covers autoescape turned off in code. Sanitizer helpers and filters are trusted by name; Loadwise does not read where a Handlebars helper or Nunjucks filter is registered.

Review the source of rich content and use escaped interpolation for ordinary text. This check leaves rendering and sanitization behavior unchanged. [Vue security guide](https://vuejs.org/guide/best-practices/security#html-injection) · [Svelte raw HTML guide](https://svelte.dev/docs/svelte/@html)

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to skip this analysis, including its template coverage notes.

```json
{ "rules": { "template-raw-html-binding": "off" } }
```
