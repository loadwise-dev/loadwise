---
section: Changed
---

- `loadwise rel contracts` compares YAML OpenAPI and Swagger documents (`openapi.yaml`, `openapi.yml`, `swagger.yaml`, `swagger.yml`) instead of skipping them. Aliases and anchors are resolved. A document is refused when its file is too large or its aliases expand to more than two million nodes, such as a large anchor reused thousands of times, or it uses more than 20,000 aliases, and a document that cannot be parsed is refused too; each is reported as an incomplete comparison instead of running out of memory. Ordinary reuse of small anchors is accepted, including anchors nested inside other anchors.
- Trace and query-plan export readers refuse files over 128 MiB, and anything that is not a regular file, with a bounded read that cannot be bypassed by a growing or endless file. They say that JSON is required for binary OTLP protobuf and that the file must be UTF-8 JSON for other encodings such as UTF-16.
