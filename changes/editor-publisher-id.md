---
section: Changed
---

The desktop extension moved to the `loadwise` publisher, so its ID is now `loadwise.loadwise`. `loadwise editor setup` uninstalls the old `IbrahimHafez1.loadwise` extension after installing the new one, and prints the command to run if that fails. Setup keeps an older local VSIX installed when the new extension is absent. `loadwise editor doctor --editor <name>` reports the old extension, alone or beside the new one, with the fix. If you installed the VSIX by hand, uninstall `IbrahimHafez1.loadwise` yourself.
