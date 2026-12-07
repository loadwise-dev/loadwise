---
section: Changed
---

- Security rule `template-injection` also covers eta, liquidjs, underscore `template` and doT, including instance methods such as `new Eta().renderString(text)` and `new Liquid().parseAndRender(text)`.
- Security rule `template-autoescape-disabled` also flags eta `autoEscape: false` and express-handlebars `compilerOptions: { noEscape: true }`, and reports as contextual an identity escape function in ejs or `Mustache.escape` and a liquidjs engine without `outputEscape`.
