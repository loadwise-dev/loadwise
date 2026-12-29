import path from 'node:path';
import type { Finding } from '../types.js';
import type { ReportEntry } from '../types/report-formats.js';
import { coverageNotes, escapeMarkup, reportRows } from './report-rows.js';

function vscodeFileUri(absPath: string, line?: number, column?: number): string {
  const slashPath = absPath.replaceAll('\\', '/');
  const normalized = slashPath.startsWith('/') ? slashPath : `/${slashPath}`;
  const encoded = normalized
    .split('/')
    .map((part, index) => (index === 1 && /^[A-Za-z]:$/.test(part) ? part : encodeURIComponent(part)))
    .join('/');
  let uri = `vscode://file${encoded}`;
  if (line !== undefined) {
    uri += `:${line}`;
    if (column !== undefined) uri += `:${column}`;
  }
  return uri;
}

function formatFixDiff(fix: Finding['fix']): string {
  if (!fix) return '';
  const lines: string[] = [];
  for (const [index, change] of (fix.changes ?? []).entries()) {
    if (index > 0) lines.push('');
    const line = change.line !== undefined ? `:${change.line}` : '';
    if (change.file) lines.push(`--- ${change.file}${line}`);
    if (change.before) {
      for (const l of change.before.replaceAll('\r\n', '\n').split('\n')) lines.push(`- ${l}`);
    }
    if (change.after) {
      for (const l of change.after.replaceAll('\r\n', '\n').split('\n')) lines.push(`+ ${l}`);
    }
  }
  if (fix.note) {
    if (lines.length) lines.push('');
    lines.push(fix.note);
  }
  return lines.join('\n');
}

function reportSummary(entries: readonly ReportEntry[]) {
  const items = entries.flatMap((entry) =>
    reportRows(entry).map(({ pillar, file, level, finding }) => ({
      pillar,
      location: file ? [file, finding.line, finding.column].filter((part) => part !== undefined).join(':') : 'Project',
      uri:
        file && finding.file ? vscodeFileUri(path.resolve(entry.root, finding.file), finding.line, finding.column) : '',
      ruleId: finding.ruleId,
      id: finding.id ? String(finding.id) : '',
      level,
      message: finding.message,
      fixDiff: formatFixDiff(finding.fix),
    })),
  );
  const rows = items.map((item) => ({ cells: [item.pillar, item.location, item.ruleId, item.level, item.message] }));
  const coverage = entries
    .flatMap(coverageNotes)
    .map(({ pillar, file, reason }) => [pillar, file, reason].filter(Boolean).join(' — '));
  const scanned = entries.filter(({ report }) => Boolean(report)).length;
  const summary = `${rows.length} finding${rows.length === 1 ? '' : 's'}. ${scanned} of ${entries.length} selected checkers ran.`;
  return { rows, items, coverage, summary, ran: scanned, selected: entries.length };
}

// "@" and a "#" before digits are written as entities: they read the same, but a pull-request comment
// no longer mentions people or links issues from text that came from the scanned code.
export function markdownCell(text: string): string {
  return escapeMarkup(text.replaceAll(/[\r\n]+/g, ' ')).replaceAll(
    /[\x60|[\]_*\\@]|#(?=\d)/g,
    (value) => `&#${value.charCodeAt(0)};`,
  );
}

const headings = ['Checker', 'Location', 'Rule', 'Level', 'Finding'];

export function formatMarkdown(entries: readonly ReportEntry[]): string {
  const { rows, coverage, summary } = reportSummary(entries);
  const findings = rows.length
    ? [
        '| ' + headings.join(' | ') + ' |',
        '| --- | --- | --- | --- | --- |',
        ...rows.map(({ cells }) => '| ' + cells.map(markdownCell).join(' | ') + ' |'),
      ]
    : [];
  const notes = coverage.length ? ['## Coverage', '', ...coverage.map((note) => '- ' + markdownCell(note)), ''] : [];
  return ['# Loadwise report', '', summary, '', ...notes, ...findings].join('\n').trimEnd();
}

interface FindingItem {
  pillar: string;
  location: string;
  uri: string;
  ruleId: string;
  id: string;
  level: string;
  message: string;
  fixDiff: string;
}

function singleLine(text: string): string {
  return text.replaceAll(/[\r\n]+/g, ' ');
}

function severityRank(level: string): number {
  if (level === 'error') return 0;
  if (level === 'warning') return 1;
  return 2;
}

function levelCounts(items: readonly FindingItem[]) {
  let errors = 0;
  let warnings = 0;
  let notes = 0;
  for (const item of items) {
    if (item.level === 'error') errors++;
    else if (item.level === 'warning') warnings++;
    else notes++;
  }
  return { errors, warnings, notes };
}

function severityBreakdown(items: readonly FindingItem[]): string {
  const { errors, warnings, notes } = levelCounts(items);
  const parts: string[] = [];
  if (errors > 0) parts.push(`${errors} error`);
  if (warnings > 0) parts.push(`${warnings} warning`);
  if (notes > 0) parts.push(`${notes} note`);
  return parts.length ? ` (${parts.join(', ')})` : '';
}

function compareText(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

function sortFindingItems(items: readonly FindingItem[]): FindingItem[] {
  return [...items].sort(
    (a, b) =>
      severityRank(a.level) - severityRank(b.level) ||
      compareText(a.pillar, b.pillar) ||
      compareText(a.location, b.location) ||
      compareText(a.ruleId, b.ruleId) ||
      compareText(a.id, b.id),
  );
}

export function formatCompact(entries: readonly ReportEntry[]): string {
  const { items, coverage, ran, selected } = reportSummary(entries);
  const sorted = sortFindingItems(items);
  const lines = sorted.map((item) => {
    const rule = item.id ? `${item.pillar}/${item.ruleId} #${item.id}` : `${item.pillar}/${item.ruleId}`;
    return `${item.level.toUpperCase().padEnd(7)}  ${rule}  ${item.location}  ${singleLine(item.message)}`;
  });
  if (coverage.length) {
    if (lines.length) lines.push('');
    lines.push('Coverage:', ...coverage.map((note) => `  - ${note}`));
  }
  if (lines.length) lines.push('');
  lines.push(
    `${sorted.length} finding${sorted.length === 1 ? '' : 's'}${severityBreakdown(sorted)}. ${ran} of ${selected} selected checkers ran.`,
  );
  return lines.join('\n');
}

interface FindingGroup {
  pillar: string;
  ruleId: string;
  level: string;
  items: FindingItem[];
}

function groupFindingItems(sorted: readonly FindingItem[]): FindingGroup[] {
  const groupsByKey = new Map<string, FindingGroup>();
  for (const item of sorted) {
    const key = `${item.pillar}\0${item.ruleId}`;
    let group = groupsByKey.get(key);
    if (!group) {
      group = { pillar: item.pillar, ruleId: item.ruleId, level: item.level, items: [] };
      groupsByKey.set(key, group);
    }
    if (severityRank(item.level) < severityRank(group.level)) group.level = item.level;
    group.items.push(item);
  }
  return [...groupsByKey.values()].sort(
    (a, b) =>
      severityRank(a.level) - severityRank(b.level) ||
      b.items.length - a.items.length ||
      compareText(a.pillar, b.pillar) ||
      compareText(a.ruleId, b.ruleId),
  );
}

function pluralSuffix(count: number): string {
  return count === 1 ? '' : 's';
}

function groupedSummaryLine(
  findingCount: number,
  groupCount: number,
  sorted: readonly FindingItem[],
  ran: number,
  selected: number,
): string {
  if (groupCount === 0) return `0 findings. ${ran} of ${selected} selected checkers ran.`;
  return `${findingCount} finding${pluralSuffix(findingCount)} across ${groupCount} rule${pluralSuffix(groupCount)}${severityBreakdown(sorted)}. ${ran} of ${selected} selected checkers ran.`;
}

export function formatGrouped(entries: readonly ReportEntry[]): string {
  const { items, coverage, ran, selected } = reportSummary(entries);
  const sorted = sortFindingItems(items);
  const groups = groupFindingItems(sorted);
  const lines: string[] = [];
  for (const [index, group] of groups.entries()) {
    if (index > 0) lines.push('');
    lines.push(
      `${group.pillar}/${group.ruleId} (${group.level}, ${group.items.length} finding${pluralSuffix(group.items.length)})`,
    );
    lines.push(`  ${singleLine(group.items[0].message)}`);
    for (const item of group.items) {
      lines.push(`    - ${item.id ? `${item.location} (#${item.id})` : item.location}`);
    }
  }
  if (coverage.length) {
    if (lines.length) lines.push('');
    lines.push('Coverage:', ...coverage.map((note) => `  - ${note}`));
  }
  if (lines.length) lines.push('');
  lines.push(groupedSummaryLine(sorted.length, groups.length, sorted, ran, selected));
  return lines.join('\n');
}

function safeJsonForScript(value: unknown): string {
  return JSON.stringify(value).replaceAll('<', '\\u003c').replaceAll('>', '\\u003e').replaceAll('&', '\\u0026');
}

export function formatHtml(entries: readonly ReportEntry[]): string {
  const { rows, items, coverage, summary, ran, selected } = reportSummary(entries);
  const { errors, warnings, notes } = levelCounts(items);
  const sorted = sortFindingItems(items);
  const payload = safeJsonForScript({
    summary,
    total: sorted.length,
    errors,
    warnings,
    notes,
    ran,
    selected,
    coverage,
    findings: sorted.map(({ pillar, location, uri, ruleId, id, level, message, fixDiff }) => ({
      pillar,
      location,
      ...(uri ? { uri } : {}),
      ruleId,
      ...(id ? { id } : {}),
      level,
      message,
      ...(fixDiff ? { fixDiff } : {}),
    })),
  });
  const style =
    ':root{--bg:#f8fafc;--card:#fff;--fg:#0f172a;--muted:#475569;--border:#e2e8f0;--err:#dc2626;--err-bg:#fee2e2;--warn:#b45309;--warn-bg:#fef3c7;--note:#0369a1;--note-bg:#e0f2fe;--accent:#2563eb}' +
    '@media(prefers-color-scheme:dark){:root{--bg:#0f172a;--card:#1e293b;--fg:#f1f5f9;--muted:#94a3b8;--border:#334155;--err:#f87171;--err-bg:#450a0a;--warn:#fbbf24;--warn-bg:#451a03;--note:#38bdf8;--note-bg:#082f49;--accent:#60a5fa}}' +
    '*{box-sizing:border-box}body{font:14px/1.5 system-ui,-apple-system,sans-serif;background:var(--bg);color:var(--fg);margin:0;padding:1.5rem}main{max-width:1200px;margin:0 auto}' +
    'h1{margin:0 0 .25rem;font-size:1.5rem}.sub{color:var(--muted);margin:0 0 1.25rem}' +
    '.cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(120px,1fr));gap:.75rem;margin-bottom:1.25rem}' +
    '.card{background:var(--card);border:1px solid var(--border);border-radius:8px;padding:.75rem 1rem}.card .n{font-size:1.5rem;font-weight:700}.card .l{color:var(--muted);font-size:.8rem;text-transform:uppercase;letter-spacing:.04em}' +
    '.controls{display:flex;flex-wrap:wrap;gap:.5rem;align-items:center;margin-bottom:1rem}' +
    '.controls input{flex:1;min-width:220px;padding:.45rem .7rem;border:1px solid var(--border);border-radius:6px;background:var(--card);color:var(--fg)}' +
    '.pill{padding:.3rem .65rem;border:1px solid var(--border);border-radius:999px;background:var(--card);color:var(--fg);cursor:pointer;font-size:.8rem}.pill.active{background:var(--accent);color:#fff;border-color:var(--accent)}' +
    '.group{background:var(--card);border:1px solid var(--border);border-radius:8px;margin-bottom:.65rem;overflow:hidden}' +
    '.group summary{padding:.65rem 1rem;cursor:pointer;display:flex;gap:.5rem;align-items:center;font-weight:600;list-style:none}' +
    '.group .msg{padding:0 1rem .5rem;color:var(--muted)}.group ul{margin:0;padding:0 1rem .75rem 2.25rem}' +
    '.badge{display:inline-block;padding:.1rem .45rem;border-radius:4px;font-size:.72rem;font-weight:600;text-transform:uppercase}' +
    '.badge-error{background:var(--err-bg);color:var(--err)}.badge-warning{background:var(--warn-bg);color:var(--warn)}.badge-note{background:var(--note-bg);color:var(--note)}' +
    '.meta{color:var(--muted);font-size:.8rem;font-weight:400;margin-left:auto}.tag{font-family:ui-monospace,monospace;font-size:.78rem;color:var(--muted)}' +
    '.loc{font-family:ui-monospace,monospace;font-size:.78rem;color:var(--accent);text-decoration:none}.loc:hover{text-decoration:underline}' +
    '.fix{margin:.35rem 0 0}.fix summary{cursor:pointer;font-size:.78rem;color:var(--accent);font-weight:500}.fix pre{margin:.3rem 0 0;padding:.5rem .7rem;border:1px solid var(--border);border-radius:6px;background:var(--bg);font-family:ui-monospace,monospace;font-size:.76rem;overflow-x:auto;white-space:pre}' +
    'table{border-collapse:collapse;width:100%;background:var(--card);border:1px solid var(--border);border-radius:8px;overflow:hidden}th,td{padding:.55rem .7rem;border-bottom:1px solid var(--border);text-align:left;vertical-align:top}td{white-space:pre-wrap;overflow-wrap:anywhere}' +
    '.cov{background:var(--card);border:1px solid var(--border);border-radius:8px;padding:.75rem 1.25rem;margin-top:1.25rem}';
  const script =
    '(function(){' +
    'var data=JSON.parse(document.getElementById("loadwise-data").textContent);' +
    'var app=document.getElementById("app");if(!app)return;' +
    'function el(t,c,x){var n=document.createElement(t);if(c)n.className=c;if(x!==undefined)n.textContent=x;return n;}' +
    'function locEl(f){if(f.uri&&f.uri.indexOf("vscode://file/")===0){var a=el("a","loc",f.location);a.href=f.uri;return a;}return el("span","tag",f.location);}' +
    'function fixEl(f){if(!f.fixDiff)return null;var d=el("details","fix");d.appendChild(el("summary","","Suggested fix"));d.appendChild(el("pre","",f.fixDiff));return d;}' +
    'var view=data.total>5?"grouped":"flat",sev="all",chk="all",q="";' +
    'var checkers=[];data.findings.forEach(function(f){if(checkers.indexOf(f.pillar)===-1)checkers.push(f.pillar);});' +
    'var controls=el("div","controls");' +
    'var search=document.createElement("input");search.type="search";search.placeholder="Filter by file, rule, #id, or message...";controls.appendChild(search);' +
    'var viewBtn=el("button","pill",view==="grouped"?"View: Grouped":"View: Table");controls.appendChild(viewBtn);' +
    'var sevWrap=el("div","controls");var chkWrap=el("div","controls");var list=el("div");' +
    'app.appendChild(controls);app.appendChild(sevWrap);if(checkers.length>1)app.appendChild(chkWrap);app.appendChild(list);' +
    'function renderPills(wrap,items,cur,onPick){wrap.textContent="";items.forEach(function(v){var b=el("button","pill"+(cur===v?" active":""),v);b.onclick=function(){onPick(v);};wrap.appendChild(b);});}' +
    'function filtered(){var s=q.toLowerCase();return data.findings.filter(function(f){if(sev!=="all"&&f.level!==sev)return false;if(chk!=="all"&&f.pillar!==chk)return false;if(s&&(f.location+" "+f.ruleId+" "+(f.id||"")+" "+f.message+" "+f.pillar).toLowerCase().indexOf(s)===-1)return false;return true;});}' +
    'function render(){' +
    'renderPills(sevWrap,["all","error","warning","note"],sev,function(v){sev=v;render();});' +
    'if(checkers.length>1)renderPills(chkWrap,["all"].concat(checkers),chk,function(v){chk=v;render();});' +
    'viewBtn.textContent=view==="grouped"?"View: Grouped":"View: Table";' +
    'var rows=filtered();list.textContent="";' +
    'if(!rows.length){list.appendChild(el("p","sub","No findings match the current filter."));return;}' +
    'if(view==="flat"){' +
    'var t=el("table"),thead=el("thead"),hr=el("tr");' +
    '["Checker","Location","Rule","Level","Finding"].forEach(function(h){var th=el("th","",h);th.scope="col";hr.appendChild(th);});' +
    'thead.appendChild(hr);t.appendChild(thead);var tb=el("tbody");' +
    'rows.forEach(function(f){var tr=el("tr");tr.appendChild(el("td","",f.pillar));var lc=el("td");lc.appendChild(locEl(f));tr.appendChild(lc);tr.appendChild(el("td","tag",f.ruleId+(f.id?" #"+f.id:"")));var lt=el("td");lt.appendChild(el("span","badge badge-"+f.level,f.level));tr.appendChild(lt);var mc=el("td","",f.message);var fd=fixEl(f);if(fd)mc.appendChild(fd);tr.appendChild(mc);tb.appendChild(tr);});' +
    't.appendChild(tb);list.appendChild(t);return;}' +
    'var map={},groups=[];rows.forEach(function(f){var k=f.pillar+"/"+f.ruleId;if(!map[k]){map[k]={key:k,level:f.level,msg:f.message,items:[]};groups.push(map[k]);}map[k].items.push(f);});' +
    'groups.forEach(function(g,idx){var d=el("details","group");if(idx<10)d.open=true;var s=el("summary");s.appendChild(el("span","badge badge-"+g.level,g.level));s.appendChild(el("span","tag",g.key));s.appendChild(el("span","meta",g.items.length+(g.items.length===1?" finding":" findings")));d.appendChild(s);d.appendChild(el("div","msg",g.msg));var ul=el("ul");g.items.forEach(function(f){var li=el("li","tag");li.appendChild(locEl(f));if(f.id)li.appendChild(document.createTextNode(" (#"+f.id+")"));var fd=fixEl(f);if(fd)li.appendChild(fd);ul.appendChild(li);});d.appendChild(ul);list.appendChild(d);});' +
    '}' +
    'search.oninput=function(){q=search.value||"";render();};' +
    'viewBtn.onclick=function(){view=view==="grouped"?"flat":"grouped";render();};' +
    'render();})();';
  const fallback = rows.length
    ? [
        '<noscript><h2>Findings</h2><table><thead><tr>' +
          headings.map((heading) => `<th scope="col">${heading}</th>`).join('') +
          '</tr></thead><tbody>',
        ...rows.map(
          ({ cells }) => '<tr>' + cells.map((part) => '<td>' + escapeMarkup(part) + '</td>').join('') + '</tr>',
        ),
        '</tbody></table></noscript>',
      ]
    : [];
  const covSection = coverage.length
    ? [
        '<section class="cov"><h2>Coverage</h2><ul>',
        ...coverage.map((note) => '<li>' + escapeMarkup(note) + '</li>'),
        '</ul></section>',
      ]
    : [];
  return [
    '<!doctype html>',
    '<html lang="en"><head><meta charset="utf-8">',
    '<meta name="viewport" content="width=device-width, initial-scale=1">',
    "<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'\">",
    '<title>Loadwise report</title>',
    '<style>' + style + '</style>',
    '</head><body><main>',
    '<h1>Loadwise report</h1>',
    '<p class="sub">' + escapeMarkup(summary) + '</p>',
    `<div class="cards"><div class="card"><div class="n">${sorted.length}</div><div class="l">Total</div></div><div class="card"><div class="n">${errors}</div><div class="l">Errors</div></div><div class="card"><div class="n">${warnings}</div><div class="l">Warnings</div></div><div class="card"><div class="n">${notes}</div><div class="l">Notes</div></div><div class="card"><div class="n">${ran}/${selected}</div><div class="l">Checkers</div></div></div>`,
    '<div id="app"></div>',
    ...fallback,
    ...covSection,
    `<script id="loadwise-data" type="application/json">${payload}</script>`,
    `<script>${script}</script>`,
    '</main></body></html>',
  ].join('\n');
}
