<!-- Home page with no <svelte:head> title, under no layout that sets one. -->
<script lang="ts">
  // expect-next: svelte-missing-route-metadata
  let tagline = 'Trips planned in minutes';
</script>

<h1>{tagline}</h1>
