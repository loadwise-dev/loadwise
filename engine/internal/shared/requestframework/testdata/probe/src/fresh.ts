import net, { Socket } from 'net';

declare function log(value: unknown): void;
declare function makeElement(): HTMLElement;

export function a(items: string[]) {
  const holder: { socket?: net.Socket; sent: number } = { sent: 0 };
  for (const item of items) {
    holder.socket = new net.Socket();
    holder.socket.write(item);
  }
}

export function b(items: string[]) {
  const holder: any = {};
  for (const item of items) {
    holder.socket = new Socket();
    holder.sent++;
    holder.socket.write(item);
  }
}

function makeSocket() {
  return new Socket();
}

export function c(items: string[]) {
  const holder: any = {};
  for (const item of items) {
    holder.socket = makeSocket();
    holder.socket.write(item);
  }
}

export function d(items: string[], enabled: boolean) {
  const holder: any = {};
  for (const item of items) {
    holder.socket = new Socket();
    if (enabled) {
      holder.socket.write(item);
    }
  }
}

export function e(items: string[]) {
  const holder: any = {};
  for (const item of items) {
    holder.socket = new Socket();
    log(item);
    holder.socket.write(item);
  }
}

export class Client {
  count = 0;
  label = 'x';
  run(items: string[]) {
    const holder: any = {};
    for (const item of items) {
      holder.socket = new Socket();
      this.count++;
      holder.socket.write(item);
    }
    for (const item of items) {
      holder.socket = new Socket();
      this.label++;
      holder.socket.write(item);
    }
  }
}

export function f(items: string[], outer: string[]) {
  const holder: any = {};
  holder.socket = new Socket();
  for (const item of items) {
    holder.socket.write(item);
  }
  while (outer.length) {
    holder.socket = new Socket();
    for (const item of items) {
      holder.socket.write(item);
    }
  }
}

export function render(data: string[]) {
  const elements = data.map((item) => {
    const element = document.createElement('div');
    element.textContent = item;
    return element;
  });
  for (const element of elements) {
    element.addEventListener('click', () => {});
  }
}

export function renderEntries(data: string[]) {
  const elements = data.map((item) => {
    const element = document.createElement('div');
    return element;
  });
  for (const [index, element] of elements.entries()) {
    element.addEventListener('click', () => {});
  }
  for (const element of elements.values()) {
    element.addEventListener('click', () => {});
  }
  for (const element of elements ?? []) {
    element.addEventListener('click', () => {});
  }
}

export function renderMutated(data: string[]) {
  const elements = data.map((item) => {
    const element = document.createElement('div');
    return element;
  });
  elements.push(document.createElement('p'));
  for (const element of elements) {
    element.addEventListener('click', () => {});
  }
}

export function renderForeign(data: string[]) {
  const elements = data.map((item) => makeElement());
  for (const element of elements) {
    element.addEventListener('click', () => {});
  }
  const second = data.map((item) => {
    if (item) return null;
    const element = document.createElement('div');
    return element;
  });
  for (const element of second) {
    element?.addEventListener('click', () => {});
  }
}

export function renderNested(data: string[], rows: number[]) {
  const elements = data.map((item) => {
    const element = document.createElement('div');
    return element;
  });
  for (const row of rows) {
    for (const element of elements) {
      element.addEventListener('click', () => {});
    }
  }
}
