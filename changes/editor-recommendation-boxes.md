---
section: Added
---

- The VS Code extension shows each recommendation as a box under the flagged line, with either a replacement or the reason and a bulleted list of steps, instead of the inlay hint. Turn it off with `loadwise.recommendationBoxes` to get the inlay hint back. Both the boxes and the inlay hints need `loadwise.inlineRecommendations` to be on, and the boxes refresh while you type. Other editors keep the inlay hint, and the language server answers a new `loadwise/recommendations` request with the structured recommendations. The extension sets the default of `comments.openView` to `never` so VS Code does not open its Comments panel by itself; this also applies to other extensions that show comments, and a user who wants the panel to open automatically sets `"comments.openView": "firstFile"`.
- If the recommendations request fails for a document, the extension shows the inlay hint for that document and returns to the box once a later refresh succeeds. A replacement that contains backticks is shown inside a code block that it cannot break out of.
