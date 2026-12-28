useEffect(() => {
  fetch('/api').then(render).catch((err) => { if (err.name === 'AbortError') throw err; report(err); });
}, []);
