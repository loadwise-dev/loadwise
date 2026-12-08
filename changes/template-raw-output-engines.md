---
section: Changed
---

Security rule `template-raw-html-binding` now also checks server-side templates: ejs `<%-`, eta `<%~`, Handlebars and Mustache `{{{…}}}` and `{{&…}}`, Nunjucks `| safe`, and Pug `!=` and `!{…}`. Layout bodies, includes and partials, string literals and known sanitizer calls stay quiet, and every finding is contextual.
