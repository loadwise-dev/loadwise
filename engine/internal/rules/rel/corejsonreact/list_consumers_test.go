package corejsonreact

import (
	"slices"
	"testing"
)

func TestListKeysForReturnedItems(t *testing.T) {
	const helper = `function cells(rows: any) { return rows.map(row => { if (row.visible) return <><b>{row.name}</b></>; }); }`
	const view = `export function View(items: any) {
  return <section>{cells(items)?.map((child, i) => <div key={i}>{child}</div>)}
    {cells(items).map((child, i) => <Container key={i}>{child}</Container>)}</section>;
}`
	for _, example := range []struct {
		source     string
		contextual bool
	}{
		{helper + view, true},
		{"export " + helper + view, false},
		{helper + view + "export { cells as render };", false},
		{helper + view + "export const raw = cells(data);", false},
		{helper + view + "export const raw = <div>{cells(data)}</div>;", false},
		{helper + view + "const more = cells(data).map((child, i) => <Box key={i}>{[child]}</Box>);", false},
		{helper + view + "pass(cells);", false},
		{helper + "export const list = cells(data).map((child, i, all) => <Box key={i}>{child}{all}</Box>);", false},
	} {
		if flags := listKeyContextFlags(t, example.source, ""); !slices.Equal(flags, []bool{example.contextual}) {
			t.Errorf("for %s got contextual flags %v, want [%v]", example.source, flags, example.contextual)
		}
	}
	unkeyed := helper + view + "export const raw = cells(data).map(child => <Box>{child}</Box>);"
	if flags := listKeyContextFlags(t, unkeyed, ""); !slices.Equal(flags, []bool{false, false}) {
		t.Errorf("an unkeyed consumer needs both warnings, got %v", flags)
	}
}

func TestListKeysForIndexedProps(t *testing.T) {
	const source = `import { Grid } from './grid';
export function View(items: any) {
  const labels = items.map(item => item.visible ? <>{item.title}</> : null);
  return <Grid titles={labels} />;
}`
	const slot = "<div key={index}><section><div>{props.titles[index]}</div></section></div>"
	for _, example := range []struct {
		body       string
		contextual bool
	}{
		{slot, true},
		{slot + "{props.titles}", false},
		{slot + "<Other {...props} />", false},
		{slot + "{props[name]}", false},
		{"<div><span>{props.titles[index]}</span></div>", false},
		{"<div key={index}><span>{props.titles}</span></div>", false},
		{"<div key={index}><span>{[props.titles[index]]}</span></div>", false},
		{"<div key={index}><Other values={props.titles[index]} /></div>", false},
	} {
		grid := `export function Grid(props: any) {
          function row(index: number) { return <>` + example.body + `</> }
          return props.names.map((_, i) => row(i));
        }`
		if flags := listKeyContextFlags(t, source, grid); !slices.Equal(flags, []bool{example.contextual}) {
			t.Errorf("for %s got %v, want [%v]", example.body, flags, example.contextual)
		}
	}
}

func TestListKeysForGroupedPropCells(t *testing.T) {
	const source = `import { Grid } from './grid';
export function View(items: any) {
  const pages = items.map(item => {
    const labels = item.rows.map(row => {
      if (row.title) return <>{row.title}</>;
      return <>{row.id}</>;
    });
    return {name: item.name, groups: [{fields: labels}, {fields: item.names}]};
  });
  return <Grid pages={pages} />;
}`
	const keyed = "group.fields.map((value, index) => <td key={index}>{value}</td>)"
	for _, example := range []struct {
		cells, extra string
		contextual   bool
	}{
		{keyed, "", true},
		{keyed, "{props.pages}", false},
		{keyed, "{selected.groups}", false},
		{keyed, "{selected[unknown]}", false},
		{keyed, "<Other {...selected} />", false},
		{keyed, "{props.pages.map(page => page.groups)}", false},
		{keyed, "{props.pages.map((page, i, all) => all)}", false},
		{"group.fields", "", false},
		{"group.fields.map(value => <td>{value}</td>)", "", false},
		{"group.fields.map((value,i) => <td key={i}>{group.fields}</td>)", "", false},
	} {
		grid := `export function Grid(props: any) {
  const count = props.pages.length;
  const header = [...props.pages].reverse().map((page, i) => <th key={i}>{page.name}</th>);
  const selected = count ? props.pages[index] : empty;
  return <table>{header}{selected.groups.map((group, i) => <tr key={i}>{` + example.cells + `}</tr>)}` + example.extra + `</table>;
}`
		want := []bool{example.contextual, example.contextual}
		if flags := listKeyContextFlags(t, source, grid); !slices.Equal(flags, want) {
			t.Errorf("for %s and %s got %v, want %v", example.cells, example.extra, flags, want)
		}
	}
}

func TestListKeysForSharedRenderer(t *testing.T) {
	const render = `function render(item:any) {
  if (item.children) return <Group key={item.id}>{item.children.map(render)}</Group>;
  return <Divider />;
}
export const menu = rows.map(render);`
	const pair = ".reduce((left, right) => <>{left}{right}</>)"
	const plain = "function draw(item: any) { return <Row />; }"
	for _, example := range []struct {
		source string
		flags  []bool
	}{
		{render, []bool{false}},
		{plain + "rows.map(draw)" + pair + "; rows.map(draw);", []bool{false}},
		{plain + "rows.map(draw); rows.map(draw)" + pair + ";", []bool{false}},
		{plain + "rows.map(draw); rows.map(item => <Row />);", []bool{false, false}},
	} {
		if flags := listKeyContextFlags(t, example.source, ""); !slices.Equal(flags, example.flags) {
			t.Errorf("for %s got contextual flags %v, want %v", example.source, flags, example.flags)
		}
	}
}

func TestListKeysForReducedPairs(t *testing.T) {
	for _, example := range []struct {
		reducer    string
		contextual bool
	}{
		{"(previous, current) => <>{previous}, {current}</>", true},
		{"(previous, current) => [previous, current]", false},
		{"(previous, current) => <>{[previous, current]}</>", false},
		{"(previous, current, index, all) => <>{previous}{current}{all}</>", false},
		{"(previous, current) => <>{previous}{current}</>, []", false},
	} {
		source := "export function View(rows:any) { return rows.map(row => <b>{row}</b>).reduce(" + example.reducer + "); }"
		if flags := listKeyContextFlags(t, source, ""); !slices.Equal(flags, []bool{example.contextual}) {
			t.Errorf("for %s got contextual flags %v, want [%v]", example.reducer, flags, example.contextual)
		}
	}
}

func TestListKeysForInlineProp(t *testing.T) {
	const source = `import { Grid } from "./grid";
  export function View(rows:any) {
    return <Grid cells={rows.map(row => row.deleted ? <span>Deleted</span> : row.name)} />;
  }`
	const wrapped = `{props.cells.map((cell,index) => {
    return <Fragment key={index}>{index > 0 ? ", " : null}{typeof cell === "string" ? <Label value={cell} /> : cell}</Fragment>
  })}`
	for _, example := range []struct {
		render     string
		contextual bool
	}{
		{wrapped, true},
		{wrapped + "{props.cells}", false},
		{wrapped + "<Other {...props} />", false},
		{wrapped + "{props[field]}", false},
		{"{props.cells.map(cell => <span>{cell}</span>)}", false},
		{"{props.cells.map((cell,i) => <span key={i}>{[cell]}</span>)}", false},
		{"{props.cells.map((cell,i) => <span key={i}>{cell}{[cell]}</span>)}", false},
	} {
		grid := "export const Grid = (props:any) => <ul className={props.style}>" + example.render + "</ul>"
		if flags := listKeyContextFlags(t, source, grid); !slices.Equal(flags, []bool{example.contextual}) {
			t.Errorf("for %s got contextual flags %v, want [%v]", example.render, flags, example.contextual)
		}
	}
}

func TestListKeysForArgumentsAccess(t *testing.T) {
	const source = `import { Grid } from "./grid";
export function View(rows: any) {
  return <Grid cells={rows.map(row => <Icon />)} />;
}`
	for _, example := range []struct {
		extra      string
		contextual bool
	}{
		{"", true},
		{"{arguments[0].cells}", false},
		{"{(() => arguments[0].cells)()}", false},
		{"{(function () { return arguments.length })()}", true},
	} {
		for _, binding := range []struct{ parameter, cells string }{{"props", "props.cells"}, {"{cells}", "cells"}} {
			grid := `export function Grid(` + binding.parameter + `: any) {
  return <>{` + binding.cells + `.map((cell, i) => <li key={i}>{cell}</li>)}` + example.extra + `</>;
}`
			if flags := listKeyContextFlags(t, source, grid); !slices.Equal(flags, []bool{example.contextual}) {
				t.Errorf("for %s with %s got contextual flags %v, want [%v]", binding.parameter, example.extra, flags, example.contextual)
			}
		}
	}
}

func TestListKeysForAppendedItems(t *testing.T) {
	for _, example := range []struct {
		caller, receiver string
		contextual       bool
	}{
		{"", "", true},
		{"render(icons)", "", false},
		{"", "render(cells)", false},
		{"", "useEffect(() => {}, [cells], cells)", false},
		{"", "other(() => {}, [cells])", false},
	} {
		source := `import Grid from "./grid";
    export function View(rows:any) {
      const icons = rows.map(row => <Icon />);
      if (rows.length > 4) icons.push(<More />);
      ` + example.caller + `
      return <Grid cells={icons} />;
    }`
		grid := `import {useEffect, useCallback} from "react";
    const Grid = ({cells}:any) => {
      const scroll = useCallback(() => {
        if (!cells || cells?.length === 0) return;
      }, [cells]);
      useEffect(() => scroll(), [cells,scroll]);
      ` + example.receiver + `
      return <ul>{cells?.map((cell,i) => <li key={i}>{cell}</li>)}</ul>
    }
    export default Grid;`
		if flags := listKeyContextFlags(t, source, grid); !slices.Equal(flags, []bool{example.contextual}) {
			t.Errorf("for %s %s got contextual flags %v, want [%v]", example.caller, example.receiver, flags, example.contextual)
		}
	}
}
