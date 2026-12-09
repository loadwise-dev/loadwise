<!-- Blog page served by its +page.ts load; the mount fetch only adds live comments. -->
<script lang="ts">
  import { onMount } from 'svelte';

  let { data } = $props();
  let comments = $state([]);

  onMount(async () => {
    const response = await fetch('/api/comments'); // clean: svelte-client-fetched-page-content
    comments = await response.json();
  });
</script>

<svelte:head>
  <title>Blog</title>
</svelte:head>

{#each data.posts as post}<p>{post.title}</p>{/each}
<aside>{comments.length} comments</aside>
