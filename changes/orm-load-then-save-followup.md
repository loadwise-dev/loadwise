---
section: Fixed
---

`orm-load-then-save` recognizes nullish early exits and readable Sequelize model attributes. Its advice preserves the selected row and original counter order, and stays quiet where opaque model configuration, hooks, validators, or versioning can change the result.
