<!--
  Card grid written as a Vue single-file component. The source rules read the <script setup> block,
  so positives measure and resize each card in one loop or start a timer on mount without unmount
  cleanup; the negative measures every card before writing. ClockBadge.vue clears its timer.
-->
<template>
  <section ref="grid" class="grid">
    <article v-for="card in cards" :key="card.id">{{ card.title }}</article>
  </section>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue';
import { gutter } from './layout';

const cards = ref<{ id: number; title: string }[]>([]);
const now = ref(Date.now());

function equalizeHeights(elements: HTMLElement[]): void {
  for (const element of elements) {
    const height = element.offsetHeight; // expect: dom-layout-thrashing
    element.style.minHeight = `${height + gutter}px`;
  }
}

function equalizeBatched(elements: HTMLElement[]): void {
  const heights = elements.map((element) => element.offsetHeight); // clean: dom-layout-thrashing
  elements.forEach((element, index) => {
    element.style.minHeight = `${heights[index] + gutter}px`;
  });
}

// expect-next: vue-watch-missing-cleanup
onMounted(() => {
  setInterval(() => (now.value = Date.now()), 1000);
});

defineExpose({ equalizeHeights, equalizeBatched });
</script>
