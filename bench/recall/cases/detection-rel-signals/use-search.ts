// Vue search composable. The positive reads a ref after the first await of watchEffect, so typing no
// longer re-runs the search; the negative reads the query before awaiting.
import { ref, watchEffect } from 'vue';

export function useSearch() {
  const query = ref('');
  const results = ref<string[]>([]);

  watchEffect(async () => {
    await fetch('/api/search/warm-up');
    const response = await fetch(`/api/search?q=${query.value}`); // expect: vue-async-effect-callback
    results.value = await response.json();
  });

  watchEffect(async () => {
    const text = query.value;
    const response = await fetch(`/api/search?q=${text}`);
    results.value = await response.json(); // clean: vue-async-effect-callback
  });

  return { query, results };
}
