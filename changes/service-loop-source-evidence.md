---
section: Fixed
---

Performance reports more per-item Medusa list calls and Payload document lookups by checking model registration, constructor injection and transaction decorators for Medusa, and database reads on both document lookup branches for Payload. Interface-only matches and lookups with preloaded documents remain contextual.
