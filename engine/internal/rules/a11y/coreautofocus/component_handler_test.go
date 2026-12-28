package coreautofocus_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
)

// explainedClicks tells for each clickable element of the source, in order, whether it has a reason.
func explainedClicks(source string) []bool {
	var explained []bool
	for _, finding := range corerules.CheckMarkupInFileSystem(nil, jsxPage(source)) {
		if finding.RuleID() == "a11y-clickable-non-interactive" {
			_, found := finding.Get("contextualReason")
			explained = append(explained, found)
		}
	}
	return explained
}

const delegatingHandler = `  function onClick(event) {
    const button = event.target?.closest('button[data-action]');
    if (button?.dataset.action === 'hide') {
      setOpen(false);
    }
  }
`

func TestHandlerIsReadInTheComponentOfTheElement(t *testing.T) {
	const list = "function List() {\n" + delegatingHandler + "  return <ul onClick={onClick}><Item /></ul>\n}\n"
	for _, test := range []struct {
		name, second string
		want         []bool
	}{
		{"the same handler again", strings.Replace(list, "List", "Other", 1), []bool{true, true}},
		{"another handler of that name", `function Card() {
  function onClick(event) {
    openCard();
  }
  return <section className="card" onClick={onClick}><b>x</b></section>
}`, []bool{true, false}},
		{"a prop of that name", `function Card({ onClick }) {
  return <section className="card" onClick={onClick}><b>x</b></section>
}`, []bool{true, false}},
	} {
		if got := explainedClicks(list + test.second); !slices.Equal(got, test.want) {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
	}
}

func TestNamedRowHandlerOfAnotherComponentIsNotRead(t *testing.T) {
	variants(t, `const openRow = () => {
  onOpen();
};
function Row() {
  return <div onClick={openRow}><Button onClick={onOpen}>more</Button><b>x</b></div>
}`, map[string]string{
		"Row()":       "Row({ openRow })",
		"  onOpen();": "  onClose();",
	}, jsxPage)
	assertClickContext(t, jsxPage(`function Row({ openRow, onOpen }) {
  return <div onClick={openRow}><Button onClick={onOpen}>more</Button><b>x</b></div>
}
function Table() {
  const openRow = () => {
    onOpen();
  };
  return <Row openRow={other} />
}`), false)
}

func TestDelegatingHandlerThatAlsoServesOtherClicks(t *testing.T) {
	variants(t, `function List() {
  function onClick(event) {
    const hit = event.target.closest('button, a.link');
    if (hit && ready) {
      setOpen(false);
    } else if (hit?.dataset.id === 'all') {
      setOpen(true);
    }
  }
  return <ul onClick={onClick}><Item /></ul>
}`, map[string]string{
		"a.link":    "a:not([href])",
		"=== 'all'": "=== chosenId",
	}, jsxPage)
	variants(t, `function Chat() {
  function onClick(event) {
    const { className, href } = event.target
    if (className == "linkified") {
      event.preventDefault()
      show(href)
    }
  }
  return <div onClick={onClick}><Log /></div>
}`, map[string]string{
		"show(href)": "openCard()\n      track(href)",
		", href }":   ", href = '/home' }",
	}, jsxPage)
}

func TestSlotButtonThatCannotStandForTheClick(t *testing.T) {
	variants(t, `function Dialog({ customButton }) {
  return <div onClick={(event) => { onConfirm(); }}>{customButton ?? (<Button kind="primary">Continue</Button>)}</div>
}`, map[string]string{
		"onConfirm();":    "if (event.target.closest('button')) return; onConfirm();",
		"customButton ??": "hideButton ||",
		`kind="primary"`:  "asChild",
	}, jsxPage)
	variants(t, `function Menu({ trigger }) {
  return <div onClick={(event) => { onSelect(); }}>{typeof trigger === 'function' ? trigger() : trigger}</div>
}`, map[string]string{
		"onSelect();":     "if (event.target.closest('button')) return; onSelect();",
		"{ trigger }":     "{ trigger }: { trigger: string }",
		"({ trigger }) {": "() {\n  const trigger = <b>x</b>;",
	}, jsxPage)
}

func TestRenderedButtonThatTheHandlerSkips(t *testing.T) {
	for handler, want := range map[string]bool{
		"() => choose(1)": true,
		"(event) => { if (event.target.closest('button')) return; choose(1); }": false,
	} {
		document := jsxPage("export const Row = () => <li onClick={" + handler + "}><Key /></li>")
		// The program that resolves the component sets this; a single parsed file has none.
		document.Roots[0].Children[0].RendersNativeButton = true
		assertClickContext(t, document, want)
	}
}
