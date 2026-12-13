---
id: a11y-html-invalid-lang
title: a11y-html-invalid-lang
description: "The html element has a malformed static language tag."
checker: accessibility
group: "Rules"
impact: medium
fixable: inline
related: [a11y-html-missing-lang]
---

## What it flags

A nonempty static `<html lang="...">` value with malformed [BCP 47 syntax](https://www.rfc-editor.org/rfc/rfc5646.html#section-2.1). Private-use and grandfathered tags are accepted. The primary language subtag must have 2 or 3 letters, so a value such as `english` is reported: no 4 to 8 letter primary subtag is registered.

Values replaced before the browser reads the page are left alone: build-time placeholders such as `%lang%`, `%paraglide.lang%`, `%VITE_APP_LANG%`, `__LANG__` and `$LANG`, and template expressions such as `{{ locale }}`, `${locale}` and `<%= locale %>`. Any value holding `%`, `$`, `{`, `}`, `[`, `]`, `<`, `>`, `#`, `@` or `.`, or starting with `__`, counts as one. A malformed tag such as `en_US` or `en us` is still reported.

## How to review or fix

Set the language tag for the actual page content, for example `lang="en-US"`.

A review edit can replace the underscore in a literal HTML language and region pair such as `en_US`. Confirm the page uses that language and region before applying the edit.
