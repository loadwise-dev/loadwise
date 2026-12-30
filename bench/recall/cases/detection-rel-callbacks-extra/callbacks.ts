declare function fetchReport(): Promise<string>;
declare function isAvailable(book: string): Promise<boolean>;

export function scheduleReport() {
  // expect-next: async-callback-unhandled-rejection
  setTimeout(async () => {
    await fetchReport();
  }, 1000);
}

export function scheduleWithFallback() {
  // clean-next: async-callback-unhandled-rejection
  setTimeout(async () => {
    try {
      await fetchReport();
    } catch (error) {
      console.error(error);
    }
  }, 1000);
}

export function queueReport(enqueue: (task: () => Promise<string>) => void) {
  setTimeout(enqueue, 1000, async () => await fetchReport()); // clean: async-callback-unhandled-rejection
}

export function retryReport() {
  // expect-next: async-callback-unhandled-rejection
  setTimeout(async () => {
    try {
      await fetchReport();
    } catch {
      return fetchReport();
    }
  }, 1000);
}

export function loadReport(): Promise<string> {
  // expect-next: async-promise-executor
  return new Promise(async (resolve) => {
    resolve(await fetchReport());
  });
}

export function loadReportWithRejection(): Promise<string> {
  // clean-next: async-promise-executor
  return new Promise((resolve, reject) => {
    fetchReport().then(resolve, reject);
  });
}

export function loadReportWithFallback(): Promise<string> {
  // clean-next: async-promise-executor
  return new Promise(async (resolve) => {
    try {
      resolve(await fetchReport());
    } catch {
      resolve('No report available');
    }
  });
}

export function availableBooks(books: string[]) {
  return books.filter(async (book) => await isAvailable(book)); // expect: async-array-predicate
}

export async function checkedBooks(books: string[]) {
  const available = await Promise.all(books.map(isAvailable));
  return books.filter((_book, index) => available[index]); // clean: async-array-predicate
}
