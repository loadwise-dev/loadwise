---
id: llm-call-without-max-tokens
title: llm-call-without-max-tokens
description: "An LLM SDK call or chat model sets no output token limit."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
---

## What it flags

An LLM call whose options object sets no output token limit, so the output length is unbounded:

| Library                | Calls                                                                                                                     | Cap key                                                                   |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| `openai`               | `chat.completions.create`, `.parse`, `.stream` (also on `beta.chat.completions`); `responses.create`, `.parse`, `.stream` | `max_completion_tokens` or `max_output_tokens` (`max_tokens` also counts) |
| Vercel AI SDK (`ai`)   | `generateText`, `streamText`, `generateObject`, `streamObject`                                                            | `maxOutputTokens` (v5) or `maxTokens` (v4), read from the installed types |
| `@google/genai`        | `models.generateContent`, `models.generateContentStream`                                                                  | `config.maxOutputTokens`                                                  |
| `@mistralai/mistralai` | `chat.complete`, `chat.stream`                                                                                            | `maxTokens`                                                               |
| `cohere-ai`            | `chat`, `chatStream`                                                                                                      | `maxTokens`                                                               |
| LangChain              | `new ChatOpenAI`, `new ChatGoogleGenerativeAI`, `new ChatMistralAI`                                                       | `maxTokens` or `maxOutputTokens`                                          |

Each call is recognized from the package's own type declarations, not from a look-alike local name, and only when those types declare the cap key. Calls with a spread or non-literal options are skipped. A Vercel AI call is checked only when its `model` is a model id string or a provider factory call such as `openai('gpt-4o')`, because a wrapped model or middleware can set a default cap; `providerOptions` or LangChain `modelKwargs` that are not object literals of primitive values, or that contain a `max...tokens` key, also keep the call quiet.

Not checked:

- Anthropic `messages.create` and LangChain `ChatAnthropic`: the SDK types require `max_tokens`, and `ChatAnthropic` applies a default cap.
- The legacy `@google/generative-ai` package: the cap can be set on `getGenerativeModel` or on each `generateContent` request, so neither site alone proves it is missing.
- A call through a renamed import, such as `import { generateText as generate } from 'ai'`, is not followed.
- A LangChain cap passed later through `.bind()` or call options is not seen, so set it on the constructor.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set `maxOutputTokens` to your feature's output budget in tokens to enable a review-only edit. The option accepts positive safe integers from 1 to 9,007,199,254,740,991 and has no default. The edit applies to OpenAI calls only and uses the parameter supported by the installed OpenAI SDK. Review how the feature handles truncated output before applying it.

Preview the individual edit with `loadwise fix perf --id <id> --dry-run`. Apply it with `loadwise fix perf --id <id>` after review. If the configured budget changes, scan again for the new ID. In the editor, choose **Review fix** to see the exact token budget and confirm the edit.

```json
{
  "rules": { "llm-call-without-max-tokens": { "level": "warn", "options": { "maxOutputTokens": 1200 } } }
}
```
