---
section: Changed
---

The desktop extension moved to the `loadwise` publisher, so its ID is now `loadwise.loadwise`. `loadwise editor setup` uninstalls the old `IbrahimHafez1.loadwise` extension after installing the new one and gives manual steps if it cannot verify the installed extensions or remove the old one. Setup keeps an older local VSIX installed when the new extension is absent. `loadwise editor doctor --editor <name>` reports the old extension, alone or beside the new one, with the fix. After a manual VSIX install, confirm that `loadwise.loadwise` is installed before removing `IbrahimHafez1.loadwise` in the Extensions view.
