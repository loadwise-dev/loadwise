---
section: Changed
---

`llm-call-without-max-tokens` now also checks OpenAI `parse()` and `stream()` calls (including `beta.chat.completions`), Vercel AI SDK `generateText`, `streamText`, `generateObject` and `streamObject`, Google GenAI `models.generateContent` and `generateContentStream`, Mistral `chat.complete` and `chat.stream`, Cohere `chat` and `chatStream`, and the LangChain `ChatOpenAI`, `ChatGoogleGenerativeAI` and `ChatMistralAI` constructors. Each call is recognized from the package's own types, and the message names the cap key the installed version declares (`maxOutputTokens` on AI SDK 5, `maxTokens` on 4). Calls whose model, provider options or `modelKwargs` may carry a cap stay quiet.
