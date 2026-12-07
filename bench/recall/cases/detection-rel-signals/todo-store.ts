// Solid todo store. Positives change a signal's array in place, read a signal after the first await of
// an async effect, or write a signal the effect reads on every run; negatives set a copy, read before
// awaiting and write only behind a guard.
import { createEffect, createSignal } from 'solid-js';

export function createTodoStore() {
  const [todos, setTodos] = createSignal<string[]>([]);
  const [filter] = createSignal('all');
  const [visits, setVisits] = createSignal(0);
  const [page, setPage] = createSignal(1);

  const add = (title: string) => {
    todos().push(title); // expect: solid-signal-mutated-in-place
    setTodos(todos());
  };

  const addCopy = (title: string) => {
    todos().push(title); // clean: solid-signal-mutated-in-place
    setTodos([...todos()]);
  };

  createEffect(async () => {
    const response = await fetch('/api/todos');
    setTodos(await response.json());
    console.info('loaded', filter()); // expect: solid-async-effect-callback
  });

  createEffect(async () => {
    const view = filter();
    const response = await fetch(`/api/todos?filter=${view}`);
    console.info('loaded', view, response.status); // clean: solid-async-effect-callback
  });

  createEffect(() => {
    console.info('visit', visits());
    setVisits(visits() + 1); // expect: solid-effect-writes-read-signal
  });

  createEffect(() => {
    if (page() > 10) setPage(10); // clean: solid-effect-writes-read-signal
  });

  return { add, addCopy, todos };
}
