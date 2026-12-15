# Eclipse with LSP4E

With Eclipse LSP4E installed, generate the server launch settings once:

```sh
npx loadwise editor setup --editor stdio
```

1. Create an **External Tools → Program** launch configuration named **Loadwise**. Set **Location** to the printed `command`. In **Arguments**, quote the first item from `args` (the CLI file path), followed by `lsp --stdio`. Use the decoded path shown by your JSON viewer or replace doubled JSON backslashes with single backslashes on Windows.
2. Set **Working Directory** to the project folder. On Windows, **Location** should point to the printed `node.exe`. For example, if the CLI path contains spaces, the **Arguments** field looks like `"C:\Tools\Loadwise Server\dist\bin\loadwise.js" lsp --stdio`.
3. Under **Preferences → Language Servers → Add**, associate the launch configuration with the text content types you want to check, such as TypeScript or JavaScript. Apply the changes.
4. Open a matching file with **Open With → Generic Editor**. LSP4E starts Loadwise for that association. Check **Problems** for findings.

Eclipse stores the associations in its workspace. After upgrading Loadwise, rerun setup and update the launch configuration if the executable or script path has changed. See the [LSP4E setup guide](https://github.com/eclipse-lsp4e/lsp4e/blob/master/documentation/using-language-server-via-configuration-no-code.md) for content types, launch configurations and diagnostics.
