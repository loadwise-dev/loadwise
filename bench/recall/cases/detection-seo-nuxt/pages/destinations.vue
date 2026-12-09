<!-- Destinations list filled in the browser after mount, and a visit counter that only posts. -->
<script setup lang="ts">
useSeoMeta({ title: 'Destinations', description: 'Places travellers love.' });

const destinations = ref([]);
const visit = ref(null);
const loading = ref(true);

onMounted(async () => {
  destinations.value = await $fetch('/api/destinations'); // expect: nuxt-client-fetched-page-content
  loading.value = false;
});

onMounted(async () => {
  visit.value = await $fetch('/api/visits', { method: 'POST' }); // clean: nuxt-client-fetched-page-content
});
</script>

<template>
  <p v-if="loading">Loading</p>
  <ul>
    <li v-for="destination in destinations" :key="destination.id">{{ destination.name }}</li>
  </ul>
  <small>{{ visit }}</small>
</template>
