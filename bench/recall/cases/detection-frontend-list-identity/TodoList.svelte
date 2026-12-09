<!--
  Svelte todo lists. Positives leave a block of editable rows unkeyed or keyed by the index; negatives
  key by id or render plain rows.
-->
<script lang="ts">
  let { todos } = $props();
</script>

<!-- expect-next: svelte-each-missing-key -->
{#each todos as todo}
  <input bind:value={todo.title} />
{/each}

<!-- clean-next: svelte-each-missing-key -->
{#each todos as todo}
  <li>{todo.title}</li>
{/each}

<!-- expect-next: svelte-index-as-key -->
{#each todos as todo, i (i)}
  <input value={todo.title} />
{/each}

<!-- clean-next: svelte-index-as-key -->
{#each todos as todo, i (todo.id)}
  <input value={todo.title} />
{/each}
