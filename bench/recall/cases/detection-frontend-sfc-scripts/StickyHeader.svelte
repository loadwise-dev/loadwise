<!--
  Sticky header written as a Svelte 5 component. The source rules read the instance <script> block,
  so positives move the header from an unthrottled scroll handler or read and write layout in one
  loop; negatives schedule the write in requestAnimationFrame or read every width first.
-->
<script lang="ts">
  import { headerHeight } from './layout';

  let { links } = $props();
  let header: HTMLElement;

  // expect-next: dom-unthrottled-scroll-resize
  window.addEventListener('scroll', function onScroll() {
    header.style.transform = `translateY(${Math.min(document.documentElement.scrollTop, headerHeight)}px)`;
  });

  let queued = false;
  // clean-next: dom-unthrottled-scroll-resize
  window.addEventListener('scroll', () => {
    if (queued) return;
    queued = true;
    requestAnimationFrame(() => {
      header.style.transform = `translateY(${Math.min(document.documentElement.scrollTop, headerHeight)}px)`;
      queued = false;
    });
  });

  export function fitLinks(items: HTMLElement[]): void {
    items.forEach((item) => {
      item.classList.toggle('wide', item.clientWidth > 120); // expect: dom-layout-thrashing
    });
  }

  export function fitLinksBatched(items: HTMLElement[]): void {
    const widths = items.map((item) => item.clientWidth); // clean: dom-layout-thrashing
    items.forEach((item, index) => item.classList.toggle('wide', widths[index] > 120));
  }
</script>

<header bind:this={header}>
  {#each links as link (link.href)}<a href={link.href}>{link.label}</a>{/each}
</header>
