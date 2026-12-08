---
section: Fixed
---

`orm-load-then-save` recognizes nullish early exits and readable Sequelize model attributes. Its advice preserves the selected row, assigned values, and counter operands, and stays quiet where known hooks, validators, versioning, or mixed writes change the semantics.
