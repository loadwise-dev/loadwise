useEffect(() => {
  fetch('/api').catch((err) => { if (signal.aborted) return; throw err; });
}, [signal]);
