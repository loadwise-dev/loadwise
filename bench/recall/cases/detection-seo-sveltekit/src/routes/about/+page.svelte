<!-- About page that writes its own title. -->
<script lang="ts">
  // clean-next: svelte-missing-route-metadata
  let team = ['Ana', 'Omar'];
</script>

<svelte:head>
  <title>About us</title>
</svelte:head>

<p>{team.join(', ')}</p>
