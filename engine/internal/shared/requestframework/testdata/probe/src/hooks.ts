import { useEffect } from 'react';
import { onMounted, onUnmounted, ref } from 'vue';
import { onMount } from 'svelte';
import Rn from 'rn';

declare const bus: any;
declare function keep(value: unknown): void;
declare function handler(event: unknown): void;
declare function other(event: unknown): void;

export function Component() {
  useEffect(() => {
    const off = bus.on('x', () => {});
    return off;
  }, []);
  useEffect(() => {
    const sub = Rn.addEventListener('change', () => {});
    return () => sub.remove();
  }, []);
  useEffect(() => {
    const sub = bus.on('y', () => {});
    return () => {
      sub();
    };
  }, []);
  useEffect(() => {
    return bus.on('direct', () => {});
  }, []);
  useEffect(() => {
    const sub = bus.on('early', () => {});
    if (bus.ready) return;
    return () => sub();
  }, []);
  onMount(() => {
    const target = new EventTarget();
    target.addEventListener('x', () => {});
    const escaping = new EventTarget();
    escaping.addEventListener('x', () => {});
    keep(escaping);
    const unsub = bus.on('z', () => {});
    return unsub;
  });
  onMount(() => {
    return bus.on({ a: 1 });
  });
}

const target = ref(window);
onMounted(() => {
  const element = target.value;
  element.addEventListener('scroll', handler);
});
onUnmounted(() => {
  target.value.removeEventListener('scroll', handler);
});

const otherTarget = ref(window);
onMounted(() => {
  const element = otherTarget.value;
  element.addEventListener('scroll', handler);
});
onUnmounted(() => {
  otherTarget.value.removeEventListener('scroll', other);
});
