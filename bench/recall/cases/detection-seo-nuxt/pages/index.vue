<!-- Landing page that never sets a title; nothing site-wide sets one either. -->
<script setup lang="ts">
// expect-next: nuxt-missing-route-metadata
const tagline = 'Trips planned in minutes';
</script>

<template>
  <h1>{{ tagline }}</h1>
</template>
