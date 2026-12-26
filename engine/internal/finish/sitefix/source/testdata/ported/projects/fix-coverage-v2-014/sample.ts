useEffect(() => {
  const controller = new AbortController();
  fetch('/api', { signal: controller.signal });
  return () => controller.abort();
}, []);
