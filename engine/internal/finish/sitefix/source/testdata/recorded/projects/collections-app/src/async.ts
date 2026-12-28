import { EventEmitter } from 'node:events';

declare function fetchUser(id: string): Promise<{ id: string }>;
declare function fetchOrders(id: string): Promise<string[]>;
declare function fetchProfile(id: string): Promise<{ bio: string }>;
declare function sendEmail(to: string): Promise<void>;
declare function processItem(item: string): Promise<void>;

export async function combinatorSerial(id: string) {
  return Promise.all([await fetchUser(id), await fetchOrders(id)]);
}

export async function knownReadsSerial(id: string) {
  const user = await fetchUser(id);
  const orders = await fetchOrders(id);
  return { user, orders };
}

export async function literalArraySerial(id: string) {
  return [await fetchUser(id), await fetchOrders(id)];
}

export async function literalObjectSerial(id: string) {
  return {
    user: await fetchUser(id),
    orders: await fetchOrders(id),
    profile: await fetchProfile(id),
  };
}

export function registerCallback(emitter: EventEmitter) {
  emitter.on('sync', async () => {
    await fetchUser('1');
  });
}

export async function returnEscapesCatch(id: string) {
  try {
    return fetchUser(id);
  } catch (err) {
    console.error(err);
    return null;
  }
}

export async function floatingCall(to: string) {
  sendEmail(to);
}

export async function floatingForEach(items: string[]) {
  items.forEach(async (item) => {
    await processItem(item);
  });
}
