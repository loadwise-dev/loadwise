---
section: Security
---

- Secret findings no longer print the first four characters of a value. Only a recognized provider token shows its public type marker (for example `AKIA` or `ghp_`); any other value is reported by key name and length.
- Tracked files and source code now share one provider token table, so a token committed in a `.env` or YAML file is found even when its variable name looks harmless. The tracked-file scanner gains npm tokens, GitLab personal access tokens, SendGrid keys, Stripe webhook signing secrets, Stripe restricted live keys and the full set of Slack token kinds.
- Both scanners now recognize OpenAI project keys, Anthropic API keys and AWS temporary access key ids, with strict length and character-set rules so placeholders and documentation examples are ignored. A real token that happens to contain `todo` or `xxx` inside its random body is still reported. For the AWS, GitHub, Slack, Stripe live and Google formats, a token with no digit is reported unless its body reads like words.
