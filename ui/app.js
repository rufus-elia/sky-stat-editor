'use strict';
const token = location.hash.slice(1), $ = id => document.getElementById(id);
const CHARS = ['Estelle', 'Joshua', 'Schera', 'Olivier', 'Kloe', 'Agate', 'Tita', 'Zin'];
const STATS = ['HP', 'STR', 'DEF', 'ATS', 'ADF', 'SPD', 'ACC', 'CRT', 'EVA', 'AEV']; // in the order of stats in game.go
const GROUPS = [['Droplets and elixirs', 0, 5], ['Cooking', 5, 10]];
// Where the sliders end. Higher values, up to the game's limit, can be typed.
const USUAL = [10000, 3000, 3000, 3000, 3000, 300, 200, 100, 200, 100];
// now is the save being shown, vals the bonuses on screen by character, opened the character whose sliders show.
let S = {}, now = null, vals = {}, opened = null, listed = '';

const el = (tag, props = {}, ...kids) => { const n = Object.assign(document.createElement(tag), props); n.append(...kids); return n; };
const names = new Intl.ListFormat('en');
const members = () => now?.members ?? [];
const same = (a, b) => a.every((v, i) => v === b[i]);
const pending = () => members().filter(m => !same(vals[m.id], m.bonus));
// Works like parts.total in game.go.
function total(p, bonus) { const t = p.rest + bonus; return Math.min(p.maxTotal, Math.max(0, t + Math.trunc(t * p.percent / 100))); }

let toastTimer;
function toast(msg, bad) {
  const t = $('toast'); t.textContent = msg; t.className = 'show' + (bad ? ' bad' : '');
  if (t.matches(':popover-open')) t.hidePopover(); t.showPopover(); // keeps it above an open window
  clearTimeout(toastTimer); toastTimer = setTimeout(() => t.className = bad ? 'bad' : '', bad ? 9000 : 4000);
}
async function call(path, body) {
  let r, j;
  try {
    r = await fetch(path, { method: body === undefined ? 'GET' : 'POST', headers: { 'X-Token': token }, body: body === undefined ? undefined : JSON.stringify(body) });
    j = await r.json();
  } catch { toast('The app has closed. Start Sky Stat Editor again.', true); return null; }
  if (!r.ok) { toast(j.error, true); return null; }
  return j;
}
const on = (action, slot = now?.slot) => `/api/${action}${slot ? '?slot=' + slot : ''}`;
function ask(title, text, yes) {
  const d = $('confirm'); d.querySelector('h2').textContent = title; d.querySelector('p').textContent = text;
  const [no, ok] = d.querySelectorAll('button'); ok.textContent = yes; d.returnValue = 'no'; d.showModal();
  return new Promise(res => { no.onclick = () => d.close('no'); ok.onclick = () => d.close('yes'); d.onclose = () => res(d.returnValue === 'yes'); });
}

function take(state) {
  S = state; now = state.open ?? null;
  vals = Object.fromEntries(members().map(m => [m.id, [...m.bonus]]));
  const usable = !state.error && !state.missing;
  $('editor').hidden = !usable || !now;
  $('findGame').hidden = state.missing !== 'game'; $('findSaves').hidden = state.missing !== 'saves'; $('noSaves').hidden = !usable || !!now;
  for (const id of ['restoreBtn', 'discardBtn', 'saveBtn']) $(id).hidden = !now;
  render();
}
// Picks up saves the game made while this window was in the background.
async function refresh() {
  if (!S.appVersion) return;
  const j = await call(on('state')); if (!j) return;
  if (!pending().length) { if (JSON.stringify(j) !== JSON.stringify(S)) take(j); return; }
  if (j.open?.slot === now.slot && j.open.hash !== now.hash) {
    notice('The game has saved over this save since you opened it, so your changes no longer fit.', 'Load the new version', () => take(j));
    return;
  }
  S = { ...j, open: S.open }; renderSaves(); renderNotice();
}

function notice(text, label, action) {
  const n = $('notice'); n.hidden = !text; n.replaceChildren();
  if (text) n.append(el('span', { textContent: text }));
  if (label) n.append(el('button', { textContent: label, onclick: action }));
}
function renderNotice() {
  if (S.error) notice(S.error, 'Try again', start);
  else if (S.running && now) notice('The game is open. If it saves to the same slot, it replaces what you change here.');
  else notice('');
}

const shot = s => `/shot?slot=${s.slot}&t=${token}&v=${s.stamp}`;
const day = s => new Date(s.time).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });
const clock = s => s.time.slice(11, 16);
const picture = s => el('img', { src: shot(s), alt: '', loading: 'lazy', onerror: e => e.target.removeAttribute('src') });
function renderSaves() {
  const key = JSON.stringify([S.saves, now?.slot]); if (key === listed) return;
  listed = key;
  const focused = $('saves').contains(document.activeElement);
  $('saves').replaceChildren(...(S.saves ?? []).map(s => {
    const chapter = [s.place ? s.title.split(' - ')[0] : '', s.difficulty].filter(Boolean).join(', ');
    const b = el('button', { onclick: () => choose(s.slot), title: [s.place, s.slot].filter(Boolean).join(', ') }, picture(s), el('span', {},
      el('b', { textContent: s.place || s.title || s.slot }), el('small', { textContent: chapter }),
      el('small', {}, `${day(s)}, ${clock(s)}`, ...(s.edited ? [' ', el('em', { textContent: 'Edited' })] : []))));
    b.dataset.slot = s.slot;
    if (s.slot === now?.slot) { b.className = 'on'; b.setAttribute('aria-current', 'true'); }
    return b;
  }));
  if (focused) $('saves').querySelector('.on')?.focus({ preventScroll: true });
}
async function choose(slot) {
  if (slot === now?.slot) return;
  if (pending().length && !await ask('Leave this save?', 'Your changes to it have not been saved.', 'Discard changes')) return;
  const j = await call(on('state', slot)); if (j) { $('toast').className = ''; take(j); $('sheet').scrollTop = 0; }
}

function renderWhich() {
  const s = S.saves?.find(x => x.slot === now?.slot); if (!s) return;
  const [h, m] = s.playtime.split(':'), played = s.playtime ? `${h} h ${+m} min played` : '';
  const more = [s.difficulty, played].filter(Boolean).join(', ');
  $('which').replaceChildren(picture(s), el('div', {}, el('h2', { textContent: s.title || s.slot }),
    ...(s.place ? [el('p', { textContent: s.place })] : [el('p')]),
    el('p', { textContent: `Saved ${day(s)} at ${clock(s)}.${more ? ` ${more}.` : ''}` })));
}

// One stat: a slider, a number box, and the total it leads to.
function field(m, i) {
  const p = m.parts[i], orig = m.orig[i], v = () => vals[m.id][i], id = `f${m.id}${i}`;
  const max = Math.max(orig, m.bonus[i]) > USUAL[i] ? p.max : USUAL[i];
  const range = el('input', { type: 'range', id, min: 0, max, step: i ? 1 : 20 });
  const num = el('input', { type: 'number', min: 0, max: p.max, step: 1, required: true });
  num.setAttribute('aria-label', `${STATS[i]} bonus`);
  const was = el('span', { className: 'was' }); was.style.setProperty('--o', Math.min(1, orig / max));
  const out = el('output', { className: 'total' }), note = el('p', { className: 'note' });
  out.htmlFor = id;
  const f = el('div', { className: 'field' }, el('label', { htmlFor: id, textContent: STATS[i] }), el('div', { className: 'track' }, was, range), num, out, note);
  const paint = skip => {
    const n = v(), a = total(p, orig), b = total(p, n), changed = n !== orig;
    if (range !== skip) range.value = n;
    if (num !== skip) num.value = n;
    range.style.setProperty('--v', Math.min(1, n / max)); range.setAttribute('aria-valuetext', n);
    was.hidden = !changed; f.classList.toggle('changed', changed);
    out.replaceChildren(...(a === b ? [el('b', { textContent: b })] : [el('s', { textContent: `${a} ≫ ` }), el('b', { textContent: b, className: b > a ? 'up' : 'down' })]));
    note.textContent = [changed && `Original: ${orig}`, b === p.maxTotal && p.rest + n > b && `The game stops at ${b}`].filter(Boolean).join('. ');
    note.hidden = !note.textContent;
  };
  const apply = (n, skip) => { vals[m.id][i] = n; paint(skip); paintRow(m); paintTop(); };
  range.oninput = () => apply(+range.value, range);
  num.oninput = () => { if (num.validity.valid) apply(+num.value, num); };
  num.onblur = () => paint();
  paint();
  return f;
}

const rowOf = id => $('rows').querySelector(`[data-id="${id}"]`);
function makeRow(m) {
  const head = el('button', { className: 'row head', type: 'button', onclick: () => toggle(m.id) },
    el('span', {}, el('b', { textContent: CHARS[m.id] }), el('small', { textContent: m.level ? `Lv. ${m.level}` : 'Not in your party yet' })),
    ...STATS.map(() => el('span', { className: 'n' })));
  const r = el('div', { className: 'person' }, head); r.dataset.id = m.id;
  return r;
}
function paintRow(m) {
  const r = rowOf(m.id), v = vals[m.id], isOpen = opened === m.id;
  r.classList.toggle('edited', !same(v, m.orig)); r.classList.toggle('open', isOpen);
  r.querySelector('.head').setAttribute('aria-expanded', isOpen);
  r.querySelectorAll('.head .n').forEach((c, i) => { c.textContent = v[i] ? `+${v[i]}` : '0'; c.className = `n${v[i] ? ' has' : ''}${v[i] !== m.orig[i] ? ' changed' : ''}`; });
  const reset = r.querySelector('.reset'); if (reset) reset.disabled = same(v, m.orig);
}
function openBody(id) {
  const m = members().find(x => x.id === id), r = rowOf(id); r.querySelector('.body')?.remove();
  r.append(el('div', { className: 'body' },
    ...GROUPS.flatMap(([title, from, to]) => [
      el('div', { className: 'field cap' }, el('h3', { textContent: title }), el('span', { textContent: 'Bonus' }), el('span', { textContent: 'Total' })),
      ...STATS.slice(from, to).map((_, i) => field(m, from + i))]),
    el('button', { type: 'button', className: 'reset', textContent: `Reset ${CHARS[id]}`, onclick: () => { vals[id] = [...m.orig]; openBody(id); paintRow(m); paintTop(); } })));
}
function toggle(id) {
  const old = opened; opened = old === id ? null : id;
  if (old !== null) { rowOf(old)?.querySelector('.body')?.remove(); paintRow(members().find(m => m.id === old)); }
  if (opened === null) return;
  openBody(id); paintRow(members().find(m => m.id === id));
  rowOf(id).scrollIntoView({ block: 'nearest' });
}

function paintTop() {
  const list = pending();
  $('status').textContent = list.length ? `${names.format(list.map(m => CHARS[m.id]))} changed, not saved yet` : now?.edited ? 'This save has your edits' : '';
  $('saveBtn').disabled = $('discardBtn').disabled = !list.length;
  $('restoreBtn').disabled = !now?.edited;
  window.onbeforeunload = list.length ? e => e.preventDefault() : null;
}
function render() {
  renderNotice(); renderSaves(); renderWhich(); paintTop();
  $('problem').hidden = !now?.error; $('problem').textContent = now?.error ?? '';
  $('table').hidden = !!now?.error || !now;
  if (!members().some(m => m.id === opened)) opened = null;
  $('rows').replaceChildren(...members().map(makeRow));
  if (opened !== null) openBody(opened);
  members().forEach(paintRow);
}

$('names').append(el('span', { textContent: 'Permanent bonuses' }), ...STATS.map(s => el('span', { textContent: s })), el('span'));
$('saveBtn').onclick = async () => {
  $('saveBtn').disabled = true;
  const j = await call(on('save'), { hash: now.hash, bonus: vals });
  if (j) { take(j); toast('Saved. Load this save in the game to see it.'); return; }
  paintTop();
  const s = await call(on('state')); if (s && s.open?.hash !== now.hash) take(s); // someone else changed the file
};
$('discardBtn').onclick = () => { for (const m of members()) vals[m.id] = [...m.bonus]; render(); toast('Changes discarded.'); };
$('restoreBtn').onclick = async () => {
  if (!await ask('Restore this save?', 'It goes back to exactly what the game saved, before your edits here.', 'Restore original')) return;
  const j = await call(on('restore'), { hash: now.hash }); if (j) { take(j); toast('Original save restored.'); }
};

function renderSettings() {
  $('gamePath').value = S.gamePath ?? ''; $('savesPath').value = S.savesPath ?? '';
  $('gameForm').querySelector('[type=button]').hidden = !S.customGame; $('savesForm').querySelector('[type=button]').hidden = !S.customSaves;
  $('gameVersion').textContent = S.gameVersion || (S.missing === 'game' ? 'Game not found' : 'Not stated in the game files');
  $('appVersion').textContent = S.appVersion ?? ''; $('backupsPath').textContent = S.backups ?? '';
}
async function setPath(body) {
  if (pending().length) { toast('Save or discard your changes first, then change the folder.', true); return; }
  const j = await call('/api/path', body); if (j) { take(j); renderSettings(); if ($('settings').open) toast('Folder changed.'); }
}
$('settingsBtn').onclick = () => { renderSettings(); $('settings').showModal(); };
$('settingsClose').onclick = () => $('settings').close();
$('openBackups').onclick = () => call('/api/open-backups', {});
for (const [form, key] of [['gameForm', 'game'], ['savesForm', 'saves'], ['findGame', 'game'], ['findSaves', 'saves']]) {
  const f = $(form).matches('form') ? $(form) : $(form).querySelector('form');
  f.onsubmit = e => { e.preventDefault(); setPath({ [key]: f.querySelector('input').value }); };
  const auto = f.querySelector('[type=button]'); if (auto) auto.onclick = () => setPath({ [key]: '' });
}
async function start() { const j = await call('/api/state'); if (j) take(j); }
window.onfocus = refresh;
new EventSource('/alive?t=' + token);
start();
