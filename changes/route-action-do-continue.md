---
section: Fixed
---

Retain authentication checks before the first possible do-loop jump and in conditions reached by local continues. Keep checks that a break or continue can bypass separate. A break or continue confined to a loop inside the rejecting branch still reaches its throw, so the condition predicate stays a guard. A switch whose clauses all reject before a jump leaves the switch keeps the same guard.
