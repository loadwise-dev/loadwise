---
id: a11y-html-missing-lang
title: a11y-html-missing-lang
description: "The html element has no lang attribute, so screen readers guess the pronunciation."
checker: accessibility
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

The html element has no lang attribute, so screen readers guess the pronunciation.

A plain `.html` file under a test directory or a fixture path is reported as contextual, because it may never be served to users.

An empty JSX layout is contextual when another `<html>` root in the file specifies a valid language. The warning remains active when the empty branch could render text, children or props supplied at runtime.

A page is also contextual when it has no title and no text of its own, when it is in a demo, generated or end-to-end test folder, when a package script writes into its folder, when the page's own script sets the language, or when a script in the same folder renders the page to an image.

The same goes for a page that a build or another project wrote, a page whose body holds nothing but scripts, a splash screen, a page laid out for printing, a page that redirects as soon as it loads, a benchmark page, and a copy of a published license. It also goes for a copied CKEditor or Sencha sample page that starts with the publisher's copyright comment, a page outside the documentation whose title ends in "test page", "dev page" or "development page" and that sits in a `dev`, `example` or `examples` folder, and a page that only tells the `go` command where a module is (a `go-import` tag with no title, text, script or refresh). In a `dev` folder, a title that ends in "- Dev" is enough.

A page that an application script fills is contextual when code that the page loads sets the document language. When other code in the package sets it and Loadwise cannot tell whether the page runs that code, the finding is contextual too and asks you to check. Code that the page never imports is no reason to hide the finding.

Flagged:

```html
<html>
```

Not flagged:

```html
<html lang="en">
```

## How to review or fix

Review which language the page is written in and set `lang` to it.

When a static HTML document already declares a single valid `xml:lang`, a review edit can copy that value into the missing `lang` attribute.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-html-missing-lang": "off" }
}
```
