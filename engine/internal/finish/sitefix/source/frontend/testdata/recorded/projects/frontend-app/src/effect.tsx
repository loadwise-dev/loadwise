import { useEffect } from 'react';

export function DataView({ url }: { url: string }) {
  useEffect(() => {
    fetch(url).then((r) => r.json());
  }, [url]);

  useEffect(() => {
    fetch(url, { method: 'GET' }).catch((err) => {
      if (err.name === 'AbortError') return;
      throw err;
    });
  }, [url]);

  useEffect(() => {
    fetch(url, { method: 'POST' });
  }, [url]);

  useEffect(() => {
    const onResize = () => console.log('resize');
    window.addEventListener('resize', onResize);
  }, []);

  useEffect(() => {
    const onScroll = () => console.log('scroll');
    document.addEventListener('scroll', onScroll, { capture: true });
  }, []);

  return null;
}
