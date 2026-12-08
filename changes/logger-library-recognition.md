---
section: Changed
---

- Security rule `secret-in-log` recognises pino, winston, bunyan, log4js, loglevel, consola, signale, nestjs-pino and NestJS `Logger` loggers by the library that declares the called method, not only by the receiver's name, and checks the bindings of a library logger's `child(...)`.
- Reliability rule `error-logged-without-stack` recognises the same loggers by type and reports a pino `logger.error('message', err)`, where pino drops the error because it follows a plain string message.
