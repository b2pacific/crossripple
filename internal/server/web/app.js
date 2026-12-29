'use strict';
const $ = id => document.getElementById(id);
let token = sessionStorage.getItem('token') || '';

// Everything from the repositories is set as text, never as HTML.
function el(tag, attrs = {}, ...children) {
  const svg = ['svg', 'g', 'rect', 'path', 'text', 'title', 'defs', 'marker'].includes(tag);
  const e = svg ? document.createElementNS('http://www.w3.org/2000/svg', tag) : document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) k.startsWith('on') ? e.addEventListener(k.slice(2), v) : e.setAttribute(k, v);
  e.append(...children);
  return e;
}

async function get(path, params = {}) {
  const res = await fetch('api/' + path + '?' + new URLSearchParams(params), token ? { headers: { Authorization: 'Bearer ' + token } } : {});
  const body = await res.json();
  if (res.status === 401) { if (!$('login').open) $('login').showModal(); }
  if (!res.ok) throw new Error(body.error);
  return body;
}

const place = p => el('button', { type: 'button', class: 'place', onclick: () => open(p) }, `${p.repo}/${p.path}:${p.line ?? p.start}`);

async function open(p) {
  const line = p.line ?? p.start;
  try {
    const f = await get('file', { repo: p.repo, path: p.path, start: Math.max(1, line - 10), end: (p.end ?? line) + 40 });
    $('fileName').textContent = `${p.repo}/${p.path}`;
    $('code').textContent = f.text.split('\n').map((l, i) => String(f.start + i).padStart(5) + (f.start + i === line ? ' ▸ ' : '   ') + l).join('\n');
    $('file').showModal();
  } catch (e) { $('note').textContent = e.message; }
}

function showImpact(im) {
  const others = im.services.length ? 'Other services that can break: ' + im.services.join(', ') : 'No other service was found that depends on it.';
  $('note').textContent = others + (im.cut ? ' The list is cut, there is more.' : '');
  const kids = {};
  im.steps.forEach((s, i) => (kids[s.from] ??= []).push(i));
  const add = (i, depth) => {
    const s = im.steps[i];
    const row = el('div', { class: 'step' + (im.services.includes(s.service) || im.services.includes(s.repo + '/' + s.service) ? ' other' : '') },
      el('strong', {}, s.symbol || '(top of the file)'), el('span', { class: 'badge' }, s.service));
    if (s.sure < 0.995) row.append(el('span', { class: 'badge' }, Math.round(100 * s.sure) + '% sure'));
    row.append(el('div', {}, place(s)), el('div', { class: 'why' }, (s.via && s.from >= 0 ? `uses ${s.via}: ` : '') + s.why));
    row.style.marginLeft = Math.min(depth, 8) * 22 + 'px';
    $('answer').append(row);
    (kids[i] || []).forEach(k => add(k, depth + 1));
  };
  (kids[-1] || []).forEach(i => add(i, 0));
  if (im.documents.length) $('answer').append(el('h2', {}, 'Documents that speak of it'));
  for (const d of im.documents) $('answer').append(el('div', { class: 'step' }, el('strong', {}, d.title || d.path), el('div', {}, place(d)), el('div', { class: 'why' }, 'names ' + d.about)));
  for (const [what, all] of [['pull requests', im.pulls], ['commits', im.commits]]) {
    if (all.length) $('answer').append(el('h2', {}, `The last ${what} that touch the same files`));
    for (const p of all) $('answer').append(el('div', { class: 'step' }, el('strong', {}, p.title), el('span', { class: 'badge' }, p.status), el('div', {}, place({ ...p, line: 1 })), el('div', { class: 'why' }, p.files.join(', ')), ...p.reasons.map(s => el('div', { class: 'why' }, 'for ' + subject(s) + ' ', place(s)))));
  }
}

// The keys of pages are numbers that nobody knows.
const subject = s => ((s.key && !s.key.includes(':') ? s.key + ' ' : '') + s.title).trim() + (s.status ? ` (${s.status})` : '');

function showAbout(a) {
  const row = s => $('answer').append(el('div', { class: 'step' }, el('strong', {}, subject(s) || s.path), el('div', {}, place(s)), el('div', { class: 'why' }, s.files ? 'changes ' + s.files.join(', ') : '')));
  if (a.path) row(a); else $('note').textContent = a.key + ' is not in the index itself, but it is named there.';
  for (const [title, all] of [['It names', a.names], ['It is named by', a.named_by]]) {
    if (all.length) $('answer').append(el('h2', {}, title));
    all.forEach(row);
  }
  if (a.cut) $('note').textContent += ' The list is cut, there is more.';
}

function showHits(r) {
  $('note').textContent = r.hits.length ? (r.semantic ? '' : 'Only words were compared, as there is no embedding model.') : 'Nothing was found.';
  for (const h of r.hits) $('answer').append(el('div', { class: 'hit' }, el('strong', {}, h.title || h.path), el('span', { class: 'badge' }, h.service), el('div', {}, place(h)), el('pre', {}, h.text)));
}

$('ask').addEventListener('submit', async e => {
  e.preventDefault();
  const q = $('q').value.trim();
  $('answer').replaceChildren();
  $('overview').hidden = !!q;
  $('note').textContent = '';
  if (!q) return;
  try {
    const mode = $('mode').value;
    const r = await (mode === 'impact' || mode === 'about' ? get(mode, { q }) : get('search', mode === 'search' ? { q } : { q, only: mode }));
    mode === 'impact' ? showImpact(r) : mode === 'about' ? showAbout(r) : showHits(r);
  } catch (err) { $('note').textContent = err.message; }
});

function drawMap(links) {
  // Two repositories can have a service with the same name.
  const label = {}, repoOf = {};
  const id = (repo, name) => { const k = repo + '/' + name; label[k] = name; repoOf[k] = repo; return k; };
  const edges = links.map(e => ({ ...e, from: id(e.from_repo, e.from), to: id(e.to_repo, e.to) }));
  const many = new Set(Object.values(repoOf)).size > 1;
  const names = [...new Set(edges.flatMap(e => [e.from, e.to]))];
  // The column of a service is the longest way to it. Circles stop the count.
  const col = Object.fromEntries(names.map(n => [n, 0]));
  for (let i = 0; i < names.length; i++) for (const e of edges) if (col[e.to] <= col[e.from] && col[e.from] + 1 < Math.min(names.length, 7)) col[e.to] = col[e.from] + 1;
  const used = [...new Set(Object.values(col))].sort((a, b) => a - b);
  const W = Math.max(150, ...names.map(n => Math.max(label[n].length * 7.4, many ? repoOf[n].length * 6 : 0) + 24)), H = many ? 44 : 32, GX = 110, GY = 18, rows = {}, at = {};
  for (const n of names.sort()) { const c = used.indexOf(col[n]); rows[c] = (rows[c] || 0) + 1; at[n] = [20 + c * (W + GX), 20 + (rows[c] - 1) * (H + GY)]; }
  const tall = Math.max(...Object.values(rows));
  for (const n of names) { const c = used.indexOf(col[n]); at[n][1] += (tall - rows[c]) * (H + GY) / 2; }
  const svg = el('svg', { width: 40 + used.length * (W + GX) - GX, height: 40 + tall * (H + GY) - GY, role: 'group', 'aria-label': 'Services' },
    el('defs', {}, el('marker', { id: 'head', viewBox: '0 0 8 8', refX: 8, refY: 4, markerWidth: 7, markerHeight: 7, orient: 'auto' }, el('path', { class: 'head', d: 'M0 0 8 4 0 8z' }))));
  const lines = [...new Set(edges.map(e => e.from + '\n' + e.to))].map(k => {
    const [from, to] = k.split('\n'), [x1, y1] = at[from], [x2, y2] = at[to];
    const back = x2 <= x1, a = x1 + (back ? 0 : W), b = x2 + (back ? W : 0), m = back ? -50 : (b - a) / 2;
    const p = el('path', { d: `M${a} ${y1 + H / 2} C${a + m} ${y1 + H / 2} ${b - m} ${y2 + H / 2} ${b} ${y2 + H / 2}`, 'marker-end': 'url(#head)' });
    svg.append(p);
    return [from, to, p];
  });
  const nodes = names.map(n => {
    const g = el('g', { class: 'node', tabindex: 0, role: 'button', transform: `translate(${at[n]})` }, el('rect', { width: W, height: H, rx: 5 }), el('text', { x: 12, y: many ? 18 : 21 }, label[n]));
    if (many) g.append(el('text', { x: 12, y: 34, class: 'repo' }, repoOf[n]));
    const pick = () => {
      $('map').classList.add('picked');
      nodes.forEach(([o, x]) => x.classList.toggle('on', o === n));
      lines.forEach(([f, t, p]) => p.classList.toggle('on', f === n || t === n));
      const row = e => el('li', {}, `${label[e.from]} → ${label[e.to]}: ${e.keys.join(', ')} (${e.kind}, ${Math.round(100 * e.sure)}% sure)`);
      $('links').replaceChildren(el('h2', {}, label[n]), el('ul', {}, ...edges.filter(e => e.from === n || e.to === n).map(row)));
    };
    g.addEventListener('click', pick);
    g.addEventListener('keydown', e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); pick(); } });
    svg.append(g);
    return [n, g];
  });
  $('map').replaceChildren(svg);
}

async function showMap() {
  const repo = $('repo').value;
  const m = await get('map', repo ? { repo } : {});
  $('links').replaceChildren();
  $('map').classList.remove('picked');
  if (m.edges.length) drawMap(m.edges); else $('map').textContent = 'No links between services were found.';
  for (const [id, title] of [['lost', 'calls for which no endpoint was found'], ['unused', 'endpoints and topics for which no use was found']]) {
    $(id + 'Title').textContent = `${m[id].length} ${title}`;
    $(id).replaceChildren(...m[id].map(l => el('li', {}, l.key + ' ', place(l))));
  }
}
$('repo').addEventListener('change', () => showMap().catch(e => { $('note').textContent = e.message; }));

async function start() {
  try {
    const repos = await get('repos');
    $('repo').replaceChildren(el('option', { value: '' }, 'All repositories'), ...repos.map(r => el('option', { value: r.name }, r.name)));
    await showMap();
    $('overview').hidden = false;
    $('note').textContent = repos.length ? `${repos.length} ${repos.length === 1 ? "repository" : "repositories"}, ${repos.reduce((n, r) => n + r.files, 0)} files` : 'Nothing is indexed yet. Run: crossripple index PATH';
  } catch (e) { $('note').textContent = e.message; }
}
$('loginForm').addEventListener('submit', e => {
  e.preventDefault();
  token = $('token').value.trim();
  sessionStorage.setItem('token', token);
  $('login').close();
  start();
});
start();
