<!--
  Clock badge whose <script setup> block starts a timer on mount and clears it on unmount, the
  negative for the timer CardGrid.vue never clears.
-->
<template>
  <time>{{ now }}</time>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue';

const now = ref(Date.now());
let refresh: ReturnType<typeof setInterval> | undefined;

// clean-next: vue-watch-missing-cleanup
onMounted(() => {
  refresh = setInterval(() => (now.value = Date.now()), 60_000);
});
onUnmounted(() => clearInterval(refresh));
</script>
