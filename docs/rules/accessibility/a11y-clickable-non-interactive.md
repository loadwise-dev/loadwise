---
id: a11y-clickable-non-interactive
title: a11y-clickable-non-interactive
description: "A clickable element may lack keyboard focus or activation, even with a button role."
checker: accessibility
group: "Rules"
impact: high
fixable: manual
---

## What it flags

An element such as a `<div>` has a click action without an apparent keyboard equivalent. For `role="button"`, the rule checks for both a Tab stop and a keyboard activation handler.

These findings are only shown with `--all-findings` when the file shows another way to do the same from the keyboard: the element holds a named button without a handler of its own, its handler only follows the link inside it, it serves the links of injected HTML, or it is a backdrop that only closes something and the file has an Escape handler or another close control. An empty backdrop that hands the click to its owner, a handler that only stops the click, and a click that only focuses a field are treated the same way. The same goes for a row whose own checkbox or button does the same, and for an element inside a Tab stop that runs the same function on Enter or Space.

In Vue, a wrapper also gets a lower-confidence finding when a control inside stops the click and performs the same action, or when a switch or checkbox with no handler is bound through `:checked` to the exact field the wrapper toggles. Check that the component renders a keyboard control and that activating it toggles the field once.

The same applies when the handler shows no action of its own: it only stops propagation, only moves focus to a text field the element holds (or only drops focus), reacts only to clicks on the element's own empty area, serves only the links clicked inside it, navigates where a link inside already leads, or also listens for changes. It applies too when the element is a Tab stop and a container above it handles keys. A Svelte `on:click|capture` handler is treated like a JSX `onClickCapture`, and a bare `on:click|stopPropagation` is not a click action.

It also applies when a keyboard control in the same component makes the same call with the same arguments, when the handler only clicks a control inside the element, when a component inside it renders a plain native button, and when a click on the background only clears a selection. The same call in a different list does not count, because it acts on another item.

A backdrop that only closes an overlay, a message that a click dismisses, a component that only wraps content its caller supplies, and a handler whose name says that it reacts to a click outside or passes the click on are only shown with `--all-findings` too. Check that Escape, a button or the wrapped control does the same.

## How to review or fix

Review whether a `<button>` or `<a>` can replace the element, or whether it needs a role, `tabIndex` and key handler. Check for delegated handlers before making changes. A JSX click handler that only stops propagation adds no action. A key handler that only stops propagation or calls `preventDefault()` cannot activate the control.

A call such as `event.stopPropagation(save())` also runs `save()`, so it still needs a keyboard equivalent. Use `--all-findings` to review React wrappers that appear to clear the same visual state as a child control. Confirm that the child can perform the action from the keyboard.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-clickable-non-interactive": "off" }
}
```
