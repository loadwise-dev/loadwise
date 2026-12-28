package coreautofocus_test

import "testing"

func TestNamedRowHandlerIsRepeatedByItsButton(t *testing.T) {
	variants(t, `function Row({ foldable, onToggle }) {
  const handleRowClick = (event) => {
    const target = event.target as Element;
    if (target.closest("button, a")) return;
    if (!(window.getSelection()?.isCollapsed ?? true)) return;
    onToggle();
  };
  return <div onClick={foldable ? handleRowClick : undefined}><span>{foldable ? (<Button aria-label="Show" onClick={onToggle}><i /></Button>) : null}</span><b>x</b></div>
}`, map[string]string{
		"onToggle();\n  };":   "onToggle();\n    onSelect();\n  };",
		"foldable ? (<Button": "wide ? (<Button",
		"onClick={onToggle}>": "onClick={onClose}>",
	}, jsxPage)
}

func TestHandlerThatServesOnlyTheControlItFinds(t *testing.T) {
	variants(t, `function List() {
  function onClick(event) {
    const button = event.target?.closest('button[data-action]');
    if (button?.dataset.action === 'hide') {
      setOpen(false);
    } else if (button?.dataset.action === 'show') {
      setOpen(true);
    }
  }
  return <ul onClick={onClick}><Item /></ul>
}`, map[string]string{
		"button[data-action]": "li[data-action]",
		"=== 'hide'":          "!== 'hide'",
		"=== 'show'":          "=== undefined",
		"} else if (button?.dataset.action === 'show') {": "} else {",
		"    if (button?": "    select();\n    if (button?",
	}, jsxPage)
}

func TestHandlerThatTakesOverMarkedLinks(t *testing.T) {
	variants(t, `class Window {
  onChatClick(event) {
    const { className, href } = event.target
    if (className == "linkified") {
      event.preventDefault()
      this.setState({ url: href })
    }
  }
  render() { return <div onClick={(event) => this.onChatClick(event)}><Chat /></div> }
}`, map[string]string{
		"event.preventDefault()": "this.track()",
		"{ url: href }":          "{ url: null }",
		"== \"linkified\"":       "!= \"linkified\"",
	}, jsxPage)
}

func TestKitSwitchChangesTheSameFlag(t *testing.T) {
	variants(t, `function Field() {
  return <span onClick={() => setOn((value) => !value)}><Switch checked={on} onCheckedChange={(checked) => setOn(checked)} onClick={(event) => event.stopPropagation()} />Suggest</span>
}`, map[string]string{
		"setOn(checked)":   "setOther(checked)",
		"checked={on}":     "checked={other}",
		"<Switch ":         "<Switch disabled ",
		"onCheckedChange=": "onValueChange=",
		"onClick={(event) => event.stopPropagation()}": "",
	}, jsxPage)
}

func TestConditionWrittenAsAnExpression(t *testing.T) {
	variants(t, `<template><div @click="trigger === 'header' && (expanded = !expanded)"><div><button type="button" @click.stop="expanded = !expanded"><i /></button><span>Title</span></div></div></template>`, map[string]string{
		`@click.stop="expanded = !expanded"`: `@click.stop="pinned = !pinned"`,
		`trigger === 'header' && (`:          `trigger === 'header' || (`,
	}, vuePage)
}

func TestSlotThatHoldsAButtonEitherWay(t *testing.T) {
	variants(t, `function Dialog({ onConfirm, customButton }) {
  return <div onClick={onConfirm}>{customButton ?? (<Button kind="primary">Continue</Button>)}</div>
}`, map[string]string{
		"customButton ?? (": "customLabel ?? (",
		"(<Button kind":     "(<Label kind",
		`kind="primary"`:    "disabled",
	}, jsxPage)
}

func TestTriggerGivenAsElementOrFunction(t *testing.T) {
	variants(t, `function Menu({ trigger }) {
  return <div onClick={() => setOpen(!open)}>{typeof trigger === 'function' ? trigger(open) : trigger}</div>
}`, map[string]string{
		"? trigger(open) : trigger": "? trigger(open) : label",
	}, jsxPage)
}
