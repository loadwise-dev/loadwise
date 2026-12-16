# Loadwise

See performance, reliability, maintainability, security, and accessibility findings in VS Code or VSCodium. The extension includes the Loadwise language server and checkers.

Open a trusted local folder or multi-root workspace in a desktop editor compatible with the VS Code 1.101 API. The extension waits for workspace trust before starting. Trust a project only if you are comfortable running its installed code.

The extension looks for a compatible Loadwise installation in each folder, including hoisted dependencies, and falls back to its bundled checkers. To choose a specific CLI, set `loadwise.cli` in your user settings to the absolute path of its `dist/bin/loadwise.js` file. The separate `loadwise.useProjectCheckers` setting controls which checkers run. Enable it to follow each folder's configured checker list.

Findings appear in **View → Problems**. Hover a diagnostic to read the explanation or open **Quick Fix** to inspect available actions. Use **Loadwise: Rescan Workspace** to refresh all folders. To apply eligible fixes on explicit saves, add this to your settings. Fixes that need individual review stay out of the batch.

```json
{
  "editor.codeActionsOnSave": {
    "source.fixAll.loadwise": "explicit"
  }
}
```

A generic `"source.fixAll"` entry, such as one set up for a linter, does not apply Loadwise fixes; only `source.fixAll.loadwise` does.

Recommendations appear below flagged lines while you type. A box shows either replacement code or guidance with the next steps. When a replacement requires review, the box asks you to check the proposed change before applying it. Set `loadwise.recommendationBoxes` to `false` to use inlay hints instead. If a box fails to load, that document falls back to hints until the next successful refresh. Set `loadwise.inlineRecommendations` to `false` to hide both.

The extension sets the default of `comments.openView` to `never`, so the Comments panel does not open by itself, also for other extensions that show comments. Set `"comments.openView": "firstFile"` to have it open automatically.

If you previously registered Loadwise with a generic LSP client, remove that client's Loadwise server entry and reload the window to avoid duplicate diagnostics.

[Installation, editor settings, and troubleshooting](https://loadwise.mintlify.app/editor) · [Loadwise project](https://github.com/loadwise-dev/loadwise)
