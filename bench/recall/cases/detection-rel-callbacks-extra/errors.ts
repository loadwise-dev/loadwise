import type { Result } from 'neverthrow';

declare function saveReport(title: string): Result<string, Error>;

export function publish(title: string) {
  saveReport(title); // expect: discarded-error-result
}

export function publishWithResult(title: string) {
  return saveReport(title); // clean: discarded-error-result
}

export function parseSettings(text: string) {
  try {
    return JSON.parse(text);
  } catch (error) {
    throw new Error('Invalid settings'); // expect: error-rethrown-without-cause
  }
}

export function parseWithCause(text: string) {
  try {
    return JSON.parse(text);
  } catch (error) {
    throw new Error('Invalid settings', { cause: error }); // clean: error-rethrown-without-cause
  }
}
