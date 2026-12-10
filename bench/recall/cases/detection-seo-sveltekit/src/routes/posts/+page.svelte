<!-- Posts list fetched in the browser after mount, and a status flag that only tracks progress. -->
<script lang="ts">
  import { onMount } from 'svelte';

  let posts = $state([]);
  let ready = $state(false);

  onMount(async () => {
    const response = await fetch('/api/posts'); // expect: svelte-client-fetched-page-content
    posts = await response.json();
  });

  onMount(async () => {
    await fetch('/api/ping'); // clean: svelte-client-fetched-page-content
    ready = true;
  });
</script>

<svelte:head>
  <title>Posts</title>
</svelte:head>

{#if ready}<span>Live</span>{/if}
{#each posts as post}<p>{post.title}</p>{/each}
