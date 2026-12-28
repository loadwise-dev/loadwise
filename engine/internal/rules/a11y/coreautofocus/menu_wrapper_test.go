package coreautofocus_test

import "testing"

func TestMenuThatClosesAfterItsItems(t *testing.T) {
	variants(t, `function Menu({ files }) {
  return <div className="menu" onClick={() => setOpen(false)}>
    {files.map((file) => <div key={file.id} onClick={() => open(file)}>{file.name}</div>)}
    <hr />
    <div onClick={create}>New</div>
  </div>
}`, map[string]string{
		"() => setOpen(false)": "() => setOpen(true)",
		"onClick={() => setOp": "onClick={() => (track(), true) && setOp",
		"<hr />":               "<video />",
		"open(file)}":          "{ event.stopPropagation(); open(file) }}",
		"    {files.map(":      "    Files {files.map(",
	}, jsxPage)
}

func TestClickOnAPageThatShutsWhatIsOpen(t *testing.T) {
	const page = `function Studio({ steps, save }) {
  const [picked, setPicked] = useState(null)
  return <main onClick={() => setPicked(null)}>
    <Steps steps={steps} onPick={setPicked} />
    <button type="button" onClick={save}>Save</button>
    <input value={picked} />
  </main>
}`
	variants(t, page, map[string]string{
		"setPicked(null)}":         "setPicked(steps[0])}",
		"onPick={setPicked}":       "picked={picked}",
		"<input value={picked} />": "<b>{picked}</b>",
		"    <Steps":               "    Clear <Steps",
	}, jsxPage)
}
