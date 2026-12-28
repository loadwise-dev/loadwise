useEffect(() => {
  fetch('/api').then((response) => response.json(), (err) => { if (err.name === 'AbortError') return; throw err; });
}, []);
