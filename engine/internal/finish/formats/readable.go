package formats

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

type reportFindingItem struct {
	pillar   string
	location string
	uri      string
	ruleID   string
	id       string
	level    string
	message  string
	fixDiff  string
}

type reportSummary struct {
	items    []reportFindingItem
	coverage []string
	summary  string
	ran      int
	selected int
}

func (item reportFindingItem) tableCells() []string {
	return []string{item.pillar, item.location, item.ruleID, item.level, item.message}
}

// rowLocation is the file, line and column of a row, or "Project" for one without a file.
func rowLocation(row reportRow) string {
	if row.file == "" {
		return "Project"
	}
	parts := []string{row.file}
	for _, position := range []string{"line", "column"} {
		if value := row.finding.Get(position); !jsv.IsUndefined(value) {
			parts = append(parts, joinPart(value))
		}
	}
	return strings.Join(parts, ":")
}

func (r *renderer) vscodeFileURI(absPath string, line, column string) string {
	slashPath := absPath
	if r.host.Windows {
		slashPath = strings.ReplaceAll(absPath, `\`, "/")
	}
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	parts := strings.Split(slashPath, "/")
	for i, part := range parts {
		if r.host.Windows && i == 1 && len(part) == 2 && part[1] == ':' && ((part[0] >= 'A' && part[0] <= 'Z') || (part[0] >= 'a' && part[0] <= 'z')) {
			continue
		}
		parts[i] = jskit.EncodeURIComponent(part)
	}
	uri := "vscode://file" + strings.Join(parts, "/")
	if line != "" {
		uri += ":" + line
		if column != "" {
			uri += ":" + column
		}
	}
	return uri
}

func appendPrefixedLines(dst []string, text, prefix string) []string {
	if text == "" {
		return dst
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		dst = append(dst, prefix+line)
	}
	return dst
}

func appendChangeDiff(dst []string, ch *jsv.Object) []string {
	file := ch.Str("file")
	if file != "" {
		line := ""
		if rawLine := ch.Get("line"); !jsv.IsUndefined(rawLine) {
			line = ":" + joinPart(rawLine)
		}
		dst = append(dst, "--- "+file+line)
	}
	dst = appendPrefixedLines(dst, ch.Str("before"), "- ")
	return appendPrefixedLines(dst, ch.Str("after"), "+ ")
}

func formatFixDiff(fixVal any) string {
	fixObj, ok := fixVal.(*jsv.Object)
	if !ok || fixObj == nil {
		return ""
	}
	var lines []string
	if changes, ok := fixObj.Array("changes"); ok {
		for i, raw := range changes {
			ch, ok := raw.(*jsv.Object)
			if !ok || ch == nil {
				continue
			}
			if i > 0 {
				lines = append(lines, "")
			}
			lines = appendChangeDiff(lines, ch)
		}
	}
	if note := fixObj.Str("note"); note != "" {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, note)
	}
	return strings.Join(lines, "\n")
}

func optionalPart(obj *jsv.Object, key string) string {
	if v := obj.Get(key); !jsv.IsUndefined(v) {
		return joinPart(v)
	}
	return ""
}

func (r *renderer) rowURI(entryRoot string, row reportRow) string {
	rawFile := jsString(row.finding.Get("file"))
	if row.file == "" || rawFile == "" {
		return ""
	}
	return r.vscodeFileURI(r.resolve(entryRoot, rawFile), optionalPart(row.finding, "line"), optionalPart(row.finding, "column"))
}

func (r *renderer) summarizeRow(entryRoot string, row reportRow, includeHTMLDetails bool) reportFindingItem {
	id := ""
	if rawID := row.finding.Get("id"); jsv.Truthy(rawID) {
		id = jsString(rawID)
	}
	item := reportFindingItem{
		pillar:   row.pillar,
		location: rowLocation(row),
		ruleID:   jsString(row.finding.Get("ruleId")),
		id:       id,
		level:    row.level,
		message:  jsString(row.finding.Get("message")),
	}
	if includeHTMLDetails {
		item.uri = r.rowURI(entryRoot, row)
		item.fixDiff = formatFixDiff(row.finding.Get("fix"))
	}
	return item
}

func (r *renderer) summarize(entries []Entry, includeHTMLDetails bool) reportSummary {
	var summary reportSummary
	for _, entry := range entries {
		for _, row := range r.reportRows(entry) {
			summary.items = append(summary.items, r.summarizeRow(entry.Root, row, includeHTMLDetails))
		}
	}
	for _, entry := range entries {
		for _, note := range r.coverageNotes(entry) {
			parts := []string{note.pillar}
			if note.file != "" {
				parts = append(parts, note.file)
			}
			if reason := note.reason; jsv.Truthy(reason) {
				parts = append(parts, jsString(reason))
			}
			summary.coverage = append(summary.coverage, strings.Join(parts, " — "))
		}
	}
	scanned := 0
	for _, entry := range entries {
		if entry.Report != nil {
			scanned++
		}
	}
	summary.ran = scanned
	summary.selected = len(entries)
	summary.summary = summaryLine(len(summary.items), scanned, len(entries))
	return summary
}

func summaryLine(findings, ran, selected int) string {
	plural := "s"
	if findings == 1 {
		plural = ""
	}
	return strconv.Itoa(findings) + " finding" + plural + ". " + strconv.Itoa(ran) + " of " + strconv.Itoa(selected) +
		" selected checkers ran."
}

// markdownCell escapes a table cell; "@" and a "#" before a digit become entities so a pull-request comment does not
// mention people or link issues from scanned text.
func markdownCell(cell string) string {
	var flattened strings.Builder
	for index := 0; index < len(cell); index++ {
		if cell[index] != '\r' && cell[index] != '\n' {
			flattened.WriteByte(cell[index])
			continue
		}
		for index+1 < len(cell) && (cell[index+1] == '\r' || cell[index+1] == '\n') {
			index++
		}
		flattened.WriteByte(' ')
	}
	escaped := escapeMarkup(flattened.String())
	var out strings.Builder
	for index := 0; index < len(escaped); index++ {
		character := escaped[index]
		switch {
		case strings.IndexByte("`|[]_*\\@", character) >= 0,
			character == '#' && index+1 < len(escaped) && escaped[index+1] >= '0' && escaped[index+1] <= '9':
			out.WriteString("&#" + strconv.Itoa(int(character)) + ";")
		default:
			out.WriteByte(character)
		}
	}
	return out.String()
}

var headings = []string{"Checker", "Location", "Rule", "Level", "Finding"}

func (r *renderer) formatMarkdown(entries []Entry) string {
	summary := r.summarize(entries, false)
	lines := []string{"# Loadwise report", "", summary.summary, ""}
	if len(summary.coverage) > 0 {
		lines = append(lines, "## Coverage", "")
		for _, note := range summary.coverage {
			lines = append(lines, "- "+markdownCell(note))
		}
		lines = append(lines, "")
	}
	if len(summary.items) > 0 {
		lines = append(lines, "| "+strings.Join(headings, " | ")+" |", "| --- | --- | --- | --- | --- |")
		for _, item := range summary.items {
			cells := item.tableCells()
			for index, cell := range cells {
				cells[index] = markdownCell(cell)
			}
			lines = append(lines, "| "+strings.Join(cells, " | ")+" |")
		}
	}
	return jskit.TrimEnd(strings.Join(lines, "\n"))
}

func collapseLines(text string) string {
	var out strings.Builder
	for index := 0; index < len(text); index++ {
		if text[index] != '\r' && text[index] != '\n' {
			out.WriteByte(text[index])
			continue
		}
		for index+1 < len(text) && (text[index+1] == '\r' || text[index+1] == '\n') {
			index++
		}
		out.WriteByte(' ')
	}
	return out.String()
}

func severityRank(level string) int {
	switch level {
	case "error":
		return 0
	case "warning":
		return 1
	default:
		return 2
	}
}

func levelCounts(items []reportFindingItem) (errorsCount, warningsCount, notesCount int) {
	for _, item := range items {
		switch item.level {
		case "error":
			errorsCount++
		case "warning":
			warningsCount++
		default:
			notesCount++
		}
	}
	return errorsCount, warningsCount, notesCount
}

func severityBreakdown(items []reportFindingItem) string {
	e, w, n := levelCounts(items)
	var parts []string
	if e > 0 {
		parts = append(parts, strconv.Itoa(e)+" error")
	}
	if w > 0 {
		parts = append(parts, strconv.Itoa(w)+" warning")
	}
	if n > 0 {
		parts = append(parts, strconv.Itoa(n)+" note")
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func sortFindingItems(items []reportFindingItem) []reportFindingItem {
	sorted := append([]reportFindingItem(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if ri, rj := severityRank(sorted[i].level), severityRank(sorted[j].level); ri != rj {
			return ri < rj
		}
		if sorted[i].pillar != sorted[j].pillar {
			return sorted[i].pillar < sorted[j].pillar
		}
		if sorted[i].location != sorted[j].location {
			return sorted[i].location < sorted[j].location
		}
		if sorted[i].ruleID != sorted[j].ruleID {
			return sorted[i].ruleID < sorted[j].ruleID
		}
		return sorted[i].id < sorted[j].id
	})
	return sorted
}

func padSeverity(level string) string {
	upper := strings.ToUpper(level)
	if len(upper) >= 7 {
		return upper
	}
	return upper + strings.Repeat(" ", 7-len(upper))
}

func (r *renderer) formatCompact(entries []Entry) string {
	summary := r.summarize(entries, false)
	sorted := sortFindingItems(summary.items)
	var lines []string
	for _, item := range sorted {
		rule := item.pillar + "/" + item.ruleID
		if item.id != "" {
			rule += " #" + item.id
		}
		lines = append(lines, padSeverity(item.level)+"  "+rule+"  "+item.location+"  "+collapseLines(item.message))
	}
	if len(summary.coverage) > 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "Coverage:")
		for _, note := range summary.coverage {
			lines = append(lines, "  - "+note)
		}
	}
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	plural := "s"
	if len(sorted) == 1 {
		plural = ""
	}
	lines = append(lines, strconv.Itoa(len(sorted))+" finding"+plural+severityBreakdown(sorted)+". "+
		strconv.Itoa(summary.ran)+" of "+strconv.Itoa(summary.selected)+" selected checkers ran.")
	return strings.Join(lines, "\n")
}

type ruleGroup struct {
	pillar string
	ruleID string
	level  string
	items  []reportFindingItem
}

func (r *renderer) formatGrouped(entries []Entry) string {
	summary := r.summarize(entries, false)
	sorted := sortFindingItems(summary.items)
	groupsByKey := map[[2]string]*ruleGroup{}
	var groups []*ruleGroup
	for _, item := range sorted {
		key := [2]string{item.pillar, item.ruleID}
		group, exists := groupsByKey[key]
		if !exists {
			group = &ruleGroup{pillar: item.pillar, ruleID: item.ruleID, level: item.level}
			groupsByKey[key] = group
			groups = append(groups, group)
		}
		if severityRank(item.level) < severityRank(group.level) {
			group.level = item.level
		}
		group.items = append(group.items, item)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if ri, rj := severityRank(groups[i].level), severityRank(groups[j].level); ri != rj {
			return ri < rj
		}
		if len(groups[i].items) != len(groups[j].items) {
			return len(groups[i].items) > len(groups[j].items)
		}
		if groups[i].pillar != groups[j].pillar {
			return groups[i].pillar < groups[j].pillar
		}
		return groups[i].ruleID < groups[j].ruleID
	})
	var lines []string
	for index, group := range groups {
		if index > 0 {
			lines = append(lines, "")
		}
		plural := "s"
		if len(group.items) == 1 {
			plural = ""
		}
		lines = append(lines, group.pillar+"/"+group.ruleID+" ("+group.level+", "+strconv.Itoa(len(group.items))+" finding"+plural+")")
		lines = append(lines, "  "+collapseLines(group.items[0].message))
		for _, item := range group.items {
			loc := item.location
			if item.id != "" {
				loc += " (#" + item.id + ")"
			}
			lines = append(lines, "    - "+loc)
		}
	}
	if len(summary.coverage) > 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "Coverage:")
		for _, note := range summary.coverage {
			lines = append(lines, "  - "+note)
		}
	}
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	findingPlural := "s"
	if len(sorted) == 1 {
		findingPlural = ""
	}
	rulePlural := "s"
	if len(groups) == 1 {
		rulePlural = ""
	}
	if len(groups) == 0 {
		lines = append(lines, "0 findings. "+strconv.Itoa(summary.ran)+" of "+strconv.Itoa(summary.selected)+" selected checkers ran.")
	} else {
		lines = append(lines, strconv.Itoa(len(sorted))+" finding"+findingPlural+" across "+strconv.Itoa(len(groups))+" rule"+rulePlural+severityBreakdown(sorted)+". "+
			strconv.Itoa(summary.ran)+" of "+strconv.Itoa(summary.selected)+" selected checkers ran.")
	}
	return strings.Join(lines, "\n")
}

func safeJSONForScript(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	replacer := strings.NewReplacer("<", `\u003c`, ">", `\u003e`, "&", `\u0026`)
	return replacer.Replace(string(raw))
}

func (r *renderer) formatHTML(entries []Entry) string {
	summary := r.summarize(entries, true)
	e, w, n := levelCounts(summary.items)
	type htmlFinding struct {
		Pillar   string `json:"pillar"`
		Location string `json:"location"`
		URI      string `json:"uri,omitempty"`
		RuleID   string `json:"ruleId"`
		ID       string `json:"id,omitempty"`
		Level    string `json:"level"`
		Message  string `json:"message"`
		FixDiff  string `json:"fixDiff,omitempty"`
	}
	type htmlPayload struct {
		Summary  string        `json:"summary"`
		Total    int           `json:"total"`
		Errors   int           `json:"errors"`
		Warnings int           `json:"warnings"`
		Notes    int           `json:"notes"`
		Ran      int           `json:"ran"`
		Selected int           `json:"selected"`
		Coverage []string      `json:"coverage"`
		Findings []htmlFinding `json:"findings"`
	}
	findings := make([]htmlFinding, 0, len(summary.items))
	for _, item := range sortFindingItems(summary.items) {
		findings = append(findings, htmlFinding{
			Pillar: item.pillar, Location: item.location, URI: item.uri, RuleID: item.ruleID,
			ID: item.id, Level: item.level, Message: item.message, FixDiff: item.fixDiff,
		})
	}
	coverage := summary.coverage
	if coverage == nil {
		coverage = []string{}
	}
	payload := safeJSONForScript(htmlPayload{
		Summary: summary.summary, Total: len(findings), Errors: e, Warnings: w, Notes: n,
		Ran: summary.ran, Selected: summary.selected, Coverage: coverage, Findings: findings,
	})
	const style = `:root{--bg:#f8fafc;--card:#fff;--fg:#0f172a;--muted:#475569;--border:#e2e8f0;--err:#dc2626;--err-bg:#fee2e2;--warn:#b45309;--warn-bg:#fef3c7;--note:#0369a1;--note-bg:#e0f2fe;--accent:#2563eb}` +
		`@media(prefers-color-scheme:dark){:root{--bg:#0f172a;--card:#1e293b;--fg:#f1f5f9;--muted:#94a3b8;--border:#334155;--err:#f87171;--err-bg:#450a0a;--warn:#fbbf24;--warn-bg:#451a03;--note:#38bdf8;--note-bg:#082f49;--accent:#60a5fa}}` +
		`*{box-sizing:border-box}body{font:14px/1.5 system-ui,-apple-system,sans-serif;background:var(--bg);color:var(--fg);margin:0;padding:1.5rem}main{max-width:1200px;margin:0 auto}` +
		`h1{margin:0 0 .25rem;font-size:1.5rem}.sub{color:var(--muted);margin:0 0 1.25rem}` +
		`.cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(120px,1fr));gap:.75rem;margin-bottom:1.25rem}` +
		`.card{background:var(--card);border:1px solid var(--border);border-radius:8px;padding:.75rem 1rem}.card .n{font-size:1.5rem;font-weight:700}.card .l{color:var(--muted);font-size:.8rem;text-transform:uppercase;letter-spacing:.04em}` +
		`.controls{display:flex;flex-wrap:wrap;gap:.5rem;align-items:center;margin-bottom:1rem}` +
		`.controls input{flex:1;min-width:220px;padding:.45rem .7rem;border:1px solid var(--border);border-radius:6px;background:var(--card);color:var(--fg)}` +
		`.pill{padding:.3rem .65rem;border:1px solid var(--border);border-radius:999px;background:var(--card);color:var(--fg);cursor:pointer;font-size:.8rem}.pill.active{background:var(--accent);color:#fff;border-color:var(--accent)}` +
		`.group{background:var(--card);border:1px solid var(--border);border-radius:8px;margin-bottom:.65rem;overflow:hidden}` +
		`.group summary{padding:.65rem 1rem;cursor:pointer;display:flex;gap:.5rem;align-items:center;font-weight:600;list-style:none}` +
		`.group .msg{padding:0 1rem .5rem;color:var(--muted)}.group ul{margin:0;padding:0 1rem .75rem 2.25rem}` +
		`.badge{display:inline-block;padding:.1rem .45rem;border-radius:4px;font-size:.72rem;font-weight:600;text-transform:uppercase}` +
		`.badge-error{background:var(--err-bg);color:var(--err)}.badge-warning{background:var(--warn-bg);color:var(--warn)}.badge-note{background:var(--note-bg);color:var(--note)}` +
		`.meta{color:var(--muted);font-size:.8rem;font-weight:400;margin-left:auto}.tag{font-family:ui-monospace,monospace;font-size:.78rem;color:var(--muted)}` +
		`.loc{font-family:ui-monospace,monospace;font-size:.78rem;color:var(--accent);text-decoration:none}.loc:hover{text-decoration:underline}` +
		`.fix{margin:.35rem 0 0}.fix summary{cursor:pointer;font-size:.78rem;color:var(--accent);font-weight:500}.fix pre{margin:.3rem 0 0;padding:.5rem .7rem;border:1px solid var(--border);border-radius:6px;background:var(--bg);font-family:ui-monospace,monospace;font-size:.76rem;overflow-x:auto;white-space:pre}` +
		`table{border-collapse:collapse;width:100%;background:var(--card);border:1px solid var(--border);border-radius:8px;overflow:hidden}th,td{padding:.55rem .7rem;border-bottom:1px solid var(--border);text-align:left;vertical-align:top}td{white-space:pre-wrap;overflow-wrap:anywhere}` +
		`.cov{background:var(--card);border:1px solid var(--border);border-radius:8px;padding:.75rem 1.25rem;margin-top:1.25rem}`
	const script = `(function(){` +
		`var data=JSON.parse(document.getElementById("loadwise-data").textContent);` +
		`var app=document.getElementById("app");if(!app)return;` +
		`function el(t,c,x){var n=document.createElement(t);if(c)n.className=c;if(x!==undefined)n.textContent=x;return n;}` +
		`function locEl(f){if(f.uri&&f.uri.indexOf("vscode://file/")===0){var a=el("a","loc",f.location);a.href=f.uri;return a;}return el("span","tag",f.location);}` +
		`function fixEl(f){if(!f.fixDiff)return null;var d=el("details","fix");d.appendChild(el("summary","","Suggested fix"));d.appendChild(el("pre","",f.fixDiff));return d;}` +
		`var view=data.total>5?"grouped":"flat",sev="all",chk="all",q="";` +
		`var checkers=[];data.findings.forEach(function(f){if(checkers.indexOf(f.pillar)===-1)checkers.push(f.pillar);});` +
		`var controls=el("div","controls");` +
		`var search=document.createElement("input");search.type="search";search.placeholder="Filter by file, rule, #id, or message...";controls.appendChild(search);` +
		`var viewBtn=el("button","pill",view==="grouped"?"View: Grouped":"View: Table");controls.appendChild(viewBtn);` +
		`var sevWrap=el("div","controls");var chkWrap=el("div","controls");var list=el("div");` +
		`app.appendChild(controls);app.appendChild(sevWrap);if(checkers.length>1)app.appendChild(chkWrap);app.appendChild(list);` +
		`function renderPills(wrap,items,cur,onPick){wrap.textContent="";items.forEach(function(v){var b=el("button","pill"+(cur===v?" active":""),v);b.onclick=function(){onPick(v);};wrap.appendChild(b);});}` +
		`function filtered(){var s=q.toLowerCase();return data.findings.filter(function(f){if(sev!=="all"&&f.level!==sev)return false;if(chk!=="all"&&f.pillar!==chk)return false;if(s&&(f.location+" "+f.ruleId+(f.id?" #"+f.id:"")+" "+f.message+" "+f.pillar).toLowerCase().indexOf(s)===-1)return false;return true;});}` +
		`function render(){` +
		`renderPills(sevWrap,["all","error","warning","note"],sev,function(v){sev=v;render();});` +
		`if(checkers.length>1)renderPills(chkWrap,["all"].concat(checkers),chk,function(v){chk=v;render();});` +
		`viewBtn.textContent=view==="grouped"?"View: Grouped":"View: Table";` +
		`var rows=filtered();list.textContent="";` +
		`if(!rows.length){list.appendChild(el("p","sub","No findings match the current filter."));return;}` +
		`if(view==="flat"){` +
		`var t=el("table"),thead=el("thead"),hr=el("tr");` +
		`["Checker","Location","Rule","Level","Finding"].forEach(function(h){var th=el("th","",h);th.scope="col";hr.appendChild(th);});` +
		`thead.appendChild(hr);t.appendChild(thead);var tb=el("tbody");` +
		`rows.forEach(function(f){var tr=el("tr");tr.appendChild(el("td","",f.pillar));var lc=el("td");lc.appendChild(locEl(f));tr.appendChild(lc);tr.appendChild(el("td","tag",f.ruleId+(f.id?" #"+f.id:"")));var lt=el("td");lt.appendChild(el("span","badge badge-"+f.level,f.level));tr.appendChild(lt);var mc=el("td","",f.message);var fd=fixEl(f);if(fd)mc.appendChild(fd);tr.appendChild(mc);tb.appendChild(tr);});` +
		`t.appendChild(tb);list.appendChild(t);return;}` +
		`var map={},groups=[];rows.forEach(function(f){var k=f.pillar+"/"+f.ruleId;if(!map[k]){map[k]={key:k,level:f.level,msg:f.message,items:[]};groups.push(map[k]);}map[k].items.push(f);});` +
		`groups.forEach(function(g,idx){var d=el("details","group");if(idx<10)d.open=true;var s=el("summary");s.appendChild(el("span","badge badge-"+g.level,g.level));s.appendChild(el("span","tag",g.key));s.appendChild(el("span","meta",g.items.length+(g.items.length===1?" finding":" findings")));d.appendChild(s);d.appendChild(el("div","msg",g.msg));var ul=el("ul");g.items.forEach(function(f){var li=el("li","tag");li.appendChild(locEl(f));if(f.id)li.appendChild(document.createTextNode(" (#"+f.id+")"));var fd=fixEl(f);if(fd)li.appendChild(fd);ul.appendChild(li);});d.appendChild(ul);list.appendChild(d);});` +
		`}` +
		`search.oninput=function(){q=search.value||"";render();};` +
		`viewBtn.onclick=function(){view=view==="grouped"?"flat":"grouped";render();};` +
		`render();})();`
	lines := []string{
		"<!doctype html>",
		`<html lang="en"><head><meta charset="utf-8">`,
		`<meta name="viewport" content="width=device-width, initial-scale=1">`,
		`<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'">`,
		"<title>Loadwise report</title>",
		"<style>" + style + "</style>",
		"</head><body><main>",
		"<h1>Loadwise report</h1>",
		`<p class="sub">` + escapeMarkup(summary.summary) + "</p>",
		`<div class="cards">` +
			`<div class="card"><div class="n">` + strconv.Itoa(len(findings)) + `</div><div class="l">Total</div></div>` +
			`<div class="card"><div class="n">` + strconv.Itoa(e) + `</div><div class="l">Errors</div></div>` +
			`<div class="card"><div class="n">` + strconv.Itoa(w) + `</div><div class="l">Warnings</div></div>` +
			`<div class="card"><div class="n">` + strconv.Itoa(n) + `</div><div class="l">Notes</div></div>` +
			`<div class="card"><div class="n">` + strconv.Itoa(summary.ran) + "/" + strconv.Itoa(summary.selected) + `</div><div class="l">Checkers</div></div>` +
			`</div>`,
		`<div id="app"></div>`,
	}
	if len(summary.items) > 0 {
		var head strings.Builder
		for _, heading := range headings {
			head.WriteString(`<th scope="col">` + heading + "</th>")
		}
		lines = append(lines, "<noscript><h2>Findings</h2><table><thead><tr>"+head.String()+"</tr></thead><tbody>")
		for _, item := range summary.items {
			var row strings.Builder
			row.WriteString("<tr>")
			for _, cell := range item.tableCells() {
				row.WriteString("<td>" + escapeMarkup(cell) + "</td>")
			}
			row.WriteString("</tr>")
			lines = append(lines, row.String())
		}
		lines = append(lines, "</tbody></table></noscript>")
	}
	if len(summary.coverage) > 0 {
		lines = append(lines, `<section class="cov"><h2>Coverage</h2><ul>`)
		for _, note := range summary.coverage {
			lines = append(lines, "<li>"+escapeMarkup(note)+"</li>")
		}
		lines = append(lines, "</ul></section>")
	}
	lines = append(lines,
		`<script id="loadwise-data" type="application/json">`+payload+`</script>`,
		`<script>`+script+`</script>`,
		"</main></body></html>",
	)
	return strings.Join(lines, "\n")
}
