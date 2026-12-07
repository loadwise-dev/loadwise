// Svelte and Solid clock helpers. Positives start a timer, socket or store subscription in a mount hook
// and drop its handle; negatives return or register a cleanup that releases it.
import { onDestroy, onMount } from 'svelte';
import { writable } from 'svelte/store';
import { createEffect, onCleanup } from 'solid-js';

const ticks = writable(0);
declare function tick(): void;

export function useSvelteClock() {
  onMount(() => {
    // expect-next: svelte-missing-cleanup
    setInterval(tick, 1000);
  });
  onMount(() => {
    // expect-next: svelte-missing-cleanup
    ticks.subscribe(tick);
  });
  onMount(() => {
    // clean-next: svelte-missing-cleanup
    const timer = setInterval(tick, 1000);
    return () => clearInterval(timer);
  });
  onMount(() => {
    // clean-next: svelte-missing-cleanup
    const unsubscribe = ticks.subscribe(tick);
    onDestroy(unsubscribe);
  });
}

export function SolidClock() {
  createEffect(() => {
    // expect-next: solid-missing-cleanup
    const timer = setInterval(tick, 1000);
  });
  createEffect(() => {
    // clean-next: solid-missing-cleanup
    const timer = setInterval(tick, 1000);
    onCleanup(() => clearInterval(timer));
  });
  return null;
}
