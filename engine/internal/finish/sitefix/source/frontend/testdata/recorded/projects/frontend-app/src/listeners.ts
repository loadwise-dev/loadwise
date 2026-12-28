// café non-ASCII prefix
export function attachListeners(el: HTMLElement) {
  el.addEventListener('wheel', (event) => {
    console.log(event.deltaY);
  });
  el.addEventListener('touchmove', function (e) {
    console.log(e.touches.length);
  });
  el.addEventListener('touchstart', (e) => {
    e.preventDefault();
  });
}
