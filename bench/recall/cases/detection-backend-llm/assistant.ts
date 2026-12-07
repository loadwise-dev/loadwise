import OpenAI from 'openai';
import { generateText, streamText, wrapLanguageModel } from 'ai';
import { openai } from '@ai-sdk/openai';
import { GoogleGenAI } from '@google/genai';
import { Mistral } from '@mistralai/mistralai';
import { CohereClientV2 } from 'cohere-ai';
import { ChatOpenAI } from '@langchain/openai';

const client = new OpenAI();
const gemini = new GoogleGenAI({});
const mistral = new Mistral();
const cohere = new CohereClientV2();
declare const cappedMiddleware: unknown;
const ask = (content: string) => [{ role: 'user', content }];

export async function summarize(text: string) {
  return client.chat.completions.stream({ model: 'gpt-4o', messages: ask(text) }); // expect: llm-call-without-max-tokens
}

export async function summarizeCapped(text: string) {
  return client.chat.completions.stream({ model: 'gpt-4o', messages: ask(text), max_completion_tokens: 400 }); // clean: llm-call-without-max-tokens
}

export async function draftReply(prompt: string) {
  return generateText({ model: openai('gpt-4o'), prompt }); // expect: llm-call-without-max-tokens
}

export async function draftReplyCapped(prompt: string) {
  return generateText({ model: openai('gpt-4o'), prompt, maxOutputTokens: 400 }); // clean: llm-call-without-max-tokens
}

export function streamReply(prompt: string) {
  const model = wrapLanguageModel({ model: openai('gpt-4o'), middleware: cappedMiddleware });
  return streamText({ model, prompt }); // clean: llm-call-without-max-tokens
}

export async function describe(contents: string) {
  return gemini.models.generateContent({ model: 'gemini-2.5-flash', contents }); // expect: llm-call-without-max-tokens
}

export async function describeCapped(contents: string) {
  return gemini.models.generateContent({ model: 'gemini-2.5-flash', contents, config: { maxOutputTokens: 400 } }); // clean: llm-call-without-max-tokens
}

export async function classify(text: string) {
  return mistral.chat.complete({ model: 'mistral-small-latest', messages: ask(text) }); // expect: llm-call-without-max-tokens
}

export async function classifyCapped(text: string) {
  return mistral.chat.complete({ model: 'mistral-small-latest', messages: ask(text), maxTokens: 50 }); // clean: llm-call-without-max-tokens
}

export async function answer(question: string) {
  return cohere.chat({ model: 'command-a-03-2025', messages: ask(question) }); // expect: llm-call-without-max-tokens
}

export async function answerCapped(question: string) {
  return cohere.chat({ model: 'command-a-03-2025', messages: ask(question), maxTokens: 300 }); // clean: llm-call-without-max-tokens
}

export const agentModel = new ChatOpenAI({ model: 'gpt-4o' }); // expect: llm-call-without-max-tokens
export const cappedAgentModel = new ChatOpenAI({ model: 'gpt-4o', maxTokens: 400 }); // clean: llm-call-without-max-tokens
