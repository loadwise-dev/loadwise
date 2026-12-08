---
section: Added
---

Performance rule `sequelize-missing-raw` flags a Sequelize `findAll`, `findOne`, `findByPk` or `findAndCountAll` read whose result is returned or JSON-serialized without `raw: true`, so a read-only response does not pay for building model instances. No fix: a human decides, because raw rows skip getters, virtuals, instance methods and the model's `toJSON`. It skips reads that set `raw`, `plain` or `include`, results used through instance methods, models with getters, `VIRTUAL` attributes or a custom `toJSON`, receivers it cannot tie to a Sequelize model, and models whose full definition it cannot see, such as a model that extends an intermediate base class or whose `init` call is in another file or built from values it cannot read.
