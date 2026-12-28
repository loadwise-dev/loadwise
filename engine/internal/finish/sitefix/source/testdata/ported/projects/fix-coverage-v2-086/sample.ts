useEffect(() => {
  fetch('/api')
    .catch((err) => { if (err.name === 'AbortError') return; throw err; })
    .then((response) => response.json());
}, []);
