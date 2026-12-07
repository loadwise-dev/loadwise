<!--
  Svelte 5 search box. The positive reads $state after the first await in an async $effect, so the
  effect stops tracking it; the negative reads the query before awaiting.
-->
<script lang="ts">
  let query = $state('');
  let results = $state<string[]>([]);

  $effect(async () => {
    await fetch('/api/search/warm-up');
    const response = await fetch(`/api/search?q=${query}`); // expect: svelte-async-effect-callback
    results = await response.json();
  });

  $effect(async () => {
    const text = query;
    const response = await fetch(`/api/search?q=${text}`);
    results = await response.json(); // clean: svelte-async-effect-callback
  });
</script>

<input bind:value={query} />
{#each results as result (result)}<p>{result}</p>{/each}
