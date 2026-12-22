useEffect(() => {
  fetch('/api').then(render).catch((err) => { if (err.name === 'AbortError') return; report(err); });
}, []);
