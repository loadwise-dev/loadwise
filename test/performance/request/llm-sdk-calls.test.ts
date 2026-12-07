import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint } from '../helpers.js';

const rule = 'llm-call-without-max-tokens';

const vercelAi = `
  export interface LanguageModel { modelId: string }
  export interface CallSettings { maxOutputTokens?: number; temperature?: number }
  export interface Options extends CallSettings {
    model: LanguageModel | string;
    prompt: string;
    providerOptions?: Record<string, Record<string, unknown>>;
  }
  export declare function generateText(options: Options): Promise<{ text: string }>;
  export declare function streamText(options: Options): { textStream: AsyncIterable<string> };
  export declare function generateObject(options: Options & { schema: unknown }): Promise<{ object: unknown }>;
  export declare function streamObject(options: Options & { schema: unknown }): {};
  export declare function wrapLanguageModel(options: { model: LanguageModel; middleware: unknown }): LanguageModel;`;
const aiFiles = {
  'node_modules/ai/index.d.ts': vercelAi,
  'node_modules/@ai-sdk/openai/index.d.ts':
    "import type { LanguageModel } from 'ai';\nexport declare const openai: (id: string) => LanguageModel;",
};
const aiHeader =
  "import { generateText, streamText, generateObject, streamObject, wrapLanguageModel } from 'ai';\nimport { openai } from '@ai-sdk/openai';\n";

function reported(source: string, files: Record<string, string>) {
  return lint(source, files)
    .filter(({ ruleId }) => ruleId === rule)
    .map(({ line, message }) => [line, /Set `([^`]+)`/.exec(message)?.[1]]);
}

test('Vercel AI SDK calls without an output cap report the key the installed major declares', () => {
  const source =
    aiHeader +
    [
      "generateText({ model: openai('gpt-4o'), prompt: 'p' });",
      "streamText({ model: 'openai/gpt-4o', prompt: 'p' });",
      "const model = openai('gpt-4o');",
      "generateObject({ model, prompt: 'p', schema: {} });",
      "streamObject({ model: model, prompt: 'p', schema: {}, providerOptions: { openai: { user: 'u' } } });",
      "generateText({ model: openai('gpt-4o'), prompt: 'p', maxOutputTokens: 500 });",
    ].join('\n');
  assert.deepEqual(reported(source, aiFiles), [
    [3, 'maxOutputTokens'],
    [4, 'maxOutputTokens'],
    [6, 'maxOutputTokens'],
    [7, 'maxOutputTokens'],
  ]);
  const v4 = { ...aiFiles, 'node_modules/ai/index.d.ts': vercelAi.replace('maxOutputTokens', 'maxTokens') };
  assert.deepEqual(reported(aiHeader + "generateText({ model: openai('gpt-4o'), prompt: 'p' });", v4), [
    [3, 'maxTokens'],
  ]);
  assert.deepEqual(
    reported(aiHeader + "generateText({ model: openai('gpt-4o'), prompt: 'p', maxTokens: 500 });", v4),
    [],
  );
});

test('Vercel AI calls stay quiet when the model, provider options or a local look-alike may set the cap', () => {
  const source =
    aiHeader +
    [
      'declare const configured: Parameters<typeof wrapLanguageModel>[0];',
      "generateText({ model: wrapLanguageModel(configured), prompt: 'p' });",
      'declare const injected: import("ai").LanguageModel;',
      "generateText({ model: injected, prompt: 'p' });",
      "generateText({ model: openai('gpt-4o'), prompt: 'p', providerOptions: { openai: { maxCompletionTokens: 9 } } });",
      'declare const providerOptions: Record<string, Record<string, unknown>>;',
      "generateText({ model: openai('gpt-4o'), prompt: 'p', providerOptions });",
      'const maxCompletionTokens = 9;',
      "generateText({ model: openai('gpt-4o'), prompt: 'p', providerOptions: { openai: { maxCompletionTokens } } });",
      'declare const openaiSettings: Record<string, unknown>;',
      "generateText({ model: openai('gpt-4o'), prompt: 'p', providerOptions: { openai: openaiSettings } });",
      'function localGenerate(options: { model: string; prompt: string }) { return options; }',
      'const local = { generateText: localGenerate };',
      "local.generateText({ model: 'm', prompt: 'p' });",
    ].join('\n');
  assert.deepEqual(reported(source, aiFiles), []);
});

const googleFiles = {
  'node_modules/@google/genai/index.d.ts': `
    export interface GenerateContentConfig { maxOutputTokens?: number; temperature?: number }
    export interface GenerateContentParameters { model: string; contents: string; config?: GenerateContentConfig }
    export declare class Models {
      generateContent: (params: GenerateContentParameters) => Promise<{}>;
      generateContentStream: (params: GenerateContentParameters) => Promise<AsyncGenerator<{}>>;
    }
    export declare class GoogleGenAI { constructor(options: { apiKey?: string }); readonly models: Models }`,
};

test('Google GenAI generateContent reports a missing config.maxOutputTokens', () => {
  const source =
    "import { GoogleGenAI } from '@google/genai';\nconst ai = new GoogleGenAI({});\n" +
    [
      "ai.models.generateContent({ model: 'gemini', contents: 'x' });",
      "ai.models.generateContentStream({ model: 'gemini', contents: 'x', config: { temperature: 1 } });",
      "ai.models.generateContent({ model: 'gemini', contents: 'x', config: { maxOutputTokens: 100 } });",
      'declare const config: import("@google/genai").GenerateContentConfig;',
      "ai.models.generateContent({ model: 'gemini', contents: 'x', config });",
    ].join('\n');
  assert.deepEqual(reported(source, googleFiles), [
    [3, 'config.maxOutputTokens'],
    [4, 'config.maxOutputTokens'],
  ]);
});

const mistralFiles = {
  'node_modules/@mistralai/mistralai/index.d.ts': `
    export interface ChatCompletionRequest { model: string; messages: unknown[]; maxTokens?: number }
    export declare class Chat { complete(request: ChatCompletionRequest): Promise<{}>; stream(request: ChatCompletionRequest): Promise<{}> }
    export declare class Mistral { constructor(options?: {}); chat: Chat }`,
};

test('Mistral chat.complete and chat.stream report a missing maxTokens', () => {
  const source =
    "import { Mistral } from '@mistralai/mistralai';\nconst client = new Mistral();\n" +
    [
      "client.chat.complete({ model: 'm', messages: [] });",
      "client.chat.stream({ model: 'm', messages: [] });",
      "client.chat.complete({ model: 'm', messages: [], maxTokens: 100 });",
    ].join('\n');
  assert.deepEqual(reported(source, mistralFiles), [
    [3, 'maxTokens'],
    [4, 'maxTokens'],
  ]);
});

const cohereFiles = {
  'node_modules/cohere-ai/index.d.ts': `
    export interface ChatRequest { model: string; messages: unknown[]; maxTokens?: number }
    export declare class CohereClientV2 { constructor(options?: {}); chat(request: ChatRequest): Promise<{}>; chatStream(request: ChatRequest): Promise<{}> }`,
};

test('Cohere chat and chatStream report a missing maxTokens', () => {
  const source =
    "import { CohereClientV2 } from 'cohere-ai';\nconst cohere = new CohereClientV2();\n" +
    [
      "cohere.chat({ model: 'command-a', messages: [] });",
      "cohere.chatStream({ model: 'command-a', messages: [] });",
      "cohere.chat({ model: 'command-a', messages: [], maxTokens: 100 });",
      'const bot = { chat(options: { model: string; messages: unknown[] }) { return options; } };',
      "bot.chat({ model: 'command-a', messages: [] });",
    ].join('\n');
  assert.deepEqual(reported(source, cohereFiles), [
    [3, 'maxTokens'],
    [4, 'maxTokens'],
  ]);
});

const langChainFiles = {
  'node_modules/@langchain/openai/index.d.ts':
    'export declare class ChatOpenAI { constructor(fields?: { model?: string; maxTokens?: number; modelKwargs?: Record<string, unknown> }) }',
  'node_modules/@langchain/google-genai/index.d.ts':
    'export declare class ChatGoogleGenerativeAI { constructor(fields?: { model?: string; maxOutputTokens?: number }) }',
  'node_modules/@langchain/mistralai/index.d.ts':
    'export declare class ChatMistralAI { constructor(fields?: { model?: string; maxTokens?: number }) }',
};

test('LangChain chat model constructors report a missing cap', () => {
  const source =
    [
      "import { ChatOpenAI } from '@langchain/openai';",
      "import { ChatGoogleGenerativeAI } from '@langchain/google-genai';",
      "import { ChatMistralAI } from '@langchain/mistralai';",
    ].join('\n') +
    '\n' +
    [
      "new ChatOpenAI({ model: 'gpt-4o' });",
      "new ChatGoogleGenerativeAI({ model: 'gemini' });",
      "new ChatMistralAI({ model: 'mistral-large' });",
      "new ChatOpenAI({ model: 'gpt-4o', maxTokens: 500 });",
      "new ChatOpenAI({ model: 'gpt-4o', modelKwargs: { max_completion_tokens: 500 } });",
      "new ChatGoogleGenerativeAI({ model: 'gemini', maxOutputTokens: 500 });",
      "new ChatMistralAI({ model: 'mistral-large', maxTokens: 500 });",
      'class ChatAnthropic { constructor(fields: { model: string }) {} }',
      "new ChatAnthropic({ model: 'claude' });",
      'new ChatOpenAI();',
      'declare const kwargs: Record<string, unknown>;',
      "new ChatOpenAI({ model: 'gpt-4o', modelKwargs: { extra: kwargs } });",
      "const user = 'u';",
      "new ChatOpenAI({ model: 'gpt-4o', modelKwargs: { user } });",
    ].join('\n');
  assert.deepEqual(reported(source, langChainFiles), [
    [4, 'maxTokens'],
    [5, 'maxOutputTokens'],
    [6, 'maxTokens'],
    [13, 'maxTokens'],
    [17, 'maxTokens'],
  ]);
});
