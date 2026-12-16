// InteracTeX click-to-edit popup: double-click the PDF -> SyncTeX reverse search ->
// edit that source block in place -> guarded save (409 = file changed).
import { latexToHTML, MATH_ENVS } from './preview.js';
import { merge3, text as mergedText, wordChanges, resolveMine, conflictLines, openConflicts } from './merge.js';

const tv = window.texview;
const viewer = document.getElementById('viewer');

// Popup width and position are kept in cookies, not localStorage: each
// helper runs on a new port (a new origin for storage), but cookies are
// shared across ports.
const getPref = (k) => (document.cookie.match(new RegExp(`(?:^|; )texview_${k}=([^;]*)`)) || [])[1];
const setPref = (k, v) => { document.cookie = `texview_${k}=${v}; path=/; max-age=31536000; SameSite=Strict`; };
const getWidth = () => Number(getPref('popup_width'));
const setWidth = (w) => setPref('popup_width', w);
// Position as fractions of the window, so it survives a resized pane.
const getPos = () => {
  const m = /^([\d.]+)_([\d.]+)$/.exec(getPref('popup_pos') || '');
  return m ? { fx: Number(m[1]), fy: Number(m[2]) } : null;
};
const setPos = (left, top) => setPref('popup_pos', `${(left / innerWidth).toFixed(4)}_${(top / innerHeight).toFixed(4)}`);
const DELIMITERS = [
  { left: '$$', right: '$$', display: true },
  { left: '\\[', right: '\\]', display: true },
  { left: '\\(', right: '\\)', display: false },
  { left: '$', right: '$', display: false },
  ...MATH_ENVS.flatMap((env) => [env, `${env}*`]).map((env) => ({
    left: `\\begin{${env}}`, right: `\\end{${env}}`, display: true,
  })),
];
const BOM = '﻿';

let current = null; // the open popup's state

function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}

async function postJSON(path, body) {
  const res = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  let data = null;
  try { data = await res.json(); } catch { /* 204 or non-JSON */ }
  return { status: res.status, data };
}

// lookup fetches the edit block for a target: a clicked point or file:line.
async function lookup(target) {
  const r = target.kind === 'point'
    ? await postJSON('/reverse', { page: target.page, x: target.x, y: target.y })
    : await postJSON('/block', { file: target.file, line: target.line });
  if (r.status === 200) return r.data;
  if (r.status === 403) throw new Error('That text comes from a file outside the project folder, which InteracTeX cannot edit.');
  if (r.status === 404) throw new Error('No source found at that spot.');
  if (r.status === 503) throw new Error('No PDF yet; wait for the build to finish.');
  throw new Error((r.data && r.data.error) || `HTTP ${r.status}`);
}

function close() {
  if (!current) return;
  current.root.remove();
  document.removeEventListener('keydown', current.onKey, true);
  current = null;
}

function place(root, target) {
  const m = 8;
  const w = root.offsetWidth;
  const h = root.offsetHeight;
  let left, top;
  const pos = getPos();
  if (pos) { // where the user last dragged it
    left = pos.fx * innerWidth;
    top = pos.fy * innerHeight;
  } else if (target.clientX !== undefined) {
    left = target.clientX;
    if (left + w > innerWidth - m) left = target.clientX - w; // flip left
    top = target.clientY + 14;
    if (top + h > innerHeight - m) top = target.clientY - h - 14; // flip up
  } else {
    left = (innerWidth - w) / 2;
    top = (innerHeight - h) / 3;
  }
  root.style.left = `${Math.max(m, Math.min(left, innerWidth - w - m))}px`;
  root.style.top = `${Math.max(m, Math.min(top, innerHeight - h - m))}px`;
}

function setLoc(st) {
  const b = st.data.block;
  st.loc.textContent = st.gone
    ? `${st.data.file}:${b.start} (deleted)`
    : `${st.data.file}:${b.start === b.end ? b.start : `${b.start}–${b.end}`}`;
}

// showNav fills the ▲ / ▼ rows. They are always shown (greyed at the start /
// end of the file), so the preview below stays in the same place.
function showNav(st) {
  for (const [row, text, to, none] of [
    [st.before, st.beforeText, st.data.prev, 'start of file'],
    [st.after, st.afterText, st.data.next, 'end of file'],
  ]) {
    text.textContent = to ? to.text.trim() : none;
    row.classList.toggle('pp-none', !to);
  }
}

// The edit box is a buffer: nothing reaches the file until Apply. The
// button shows "Apply" while there are unapplied edits, "✓ Applied" (green)
// once the latest edit is in the file, and a disabled "Apply" before any.
function dirty(st) {
  return !!st.data && !st.ta.hidden && st.ta.value !== st.initial;
}
function updateButton(st) {
  const applied = st.applied && !dirty(st);
  st.saveBtn.textContent = applied ? '✓ Applied' : 'Apply';
  st.saveBtn.classList.toggle('applied', applied);
  st.saveBtn.disabled = !st.data || st.busy || st.conflict || (!applied && !dirty(st));
  st.saveBtn.title = applied ? 'Applied to the file. Click to close.' : 'Apply to the file and close (Ctrl+Enter applies and stays open)';
  // Leaving drops unapplied edits, so it is "Cancel" then, else "Close".
  const leave = dirty(st) ? 'Cancel' : 'Close';
  st.cancelBtn.textContent = leave;
  st.hintEsc.textContent = ` · Esc ${leave.toLowerCase()}`;
}

function showBlock(st, data) {
  st.data = data;
  if (st.hlLayer) clearMarks(st);
  if (st.compareBox) hideCompare(st);
  st.applied = false;
  st.gone = false;
  st.ta.readOnly = false;
  const b = data.block;
  st.bom = b.start === 1 && b.text.startsWith(BOM);
  const text = st.bom ? b.text.slice(1) : b.text;
  setLoc(st);
  showNav(st);
  st.ta.value = text;
  st.initial = text;
  st.ta.rows = Math.min(18, Math.max(3, text.split('\n').length + 1));
  updateButton(st);
  // Caret at the start of the clicked line.
  const lines = text.split('\n');
  let off = 0;
  for (let i = 0; i < Math.min(data.line - b.start, lines.length); i++) off += lines[i].length + 1;
  st.ta.setSelectionRange(off, off);
  renderPreview(st);
}

// snapshot records the whole file as the popup sees it, so a later outside
// change (Claude, another editor) can be traced back to this block.
async function snapshot(st) {
  st.full = null;
  if (!st.data) return;
  const r = await postJSON('/file', { file: st.data.file });
  if (current === st && r.status === 200) st.full = r.data.block.text;
}

// track runs after the file may have changed outside the popup. It follows
// the block to where it is now. If its text changed and nothing here is
// unapplied, the popup takes the new text and flashes; with unapplied edits
// it only warns (applying will then report the conflict).
async function track(st) {
  if (current !== st || !st.data || st.full === null || st.busy || st.conflict || st.gone) return;
  if (st.tracking) { st.trackAgain = true; return; }
  st.tracking = true;
  try {
    const b = st.data.block;
    const r = await postJSON('/track', { file: st.data.file, start: b.start, end: b.end, old: st.full });
    if (current !== st || r.status !== 200 || st.busy || st.data.block !== b) return;
    const d = r.data;
    if (!d.touched) { // same text, maybe moved
      st.full = d.full;
      st.data.block = d.block;
      st.data.prev = d.prev;
      st.data.next = d.next;
      st.target = { kind: 'line', file: d.file, line: d.block.start };
      setLoc(st);
      showNav(st);
      return;
    }
    if (dirty(st)) {
      if (d.gone) {
        setMsg(st, 'This part was deleted in the file while you were editing. Your text is kept here to copy; applying will report the conflict.', 'warn');
        return;
      }
      mergeOutside(st, d);
      return;
    }
    // Nothing unapplied here: take the file's new text.
    st.full = d.full;
    const caret = st.ta.selectionStart;
    const top = st.ta.scrollTop;
    const before = st.ta.value;
    showBlock(st, d);
    st.target = { kind: 'line', file: d.file, line: d.block.start };
    if (d.gone) {
      st.gone = true;
      st.ta.readOnly = true;
      setLoc(st);
      setMsg(st, 'This part was deleted in the file. Use ▲ / ▼ to move on, or Esc to close.', 'warn');
    } else {
      st.ta.setSelectionRange(Math.min(caret, st.ta.value.length), Math.min(caret, st.ta.value.length));
      st.ta.scrollTop = top;
      setMsg(st, 'Updated: this part changed in the file (changes marked).');
      markText(st, before, st.ta.value);
    }
    flash(st);
  } finally {
    st.tracking = false;
    if (st.trackAgain) { st.trackAgain = false; track(st); }
  }
}

// mergeOutside handles an outside change to the block while the popup holds
// unapplied edits. base is what both started from (the file's text when the
// popup loaded or last applied), mine the edit box, theirs the file now.
// Edits to different lines merge into the edit box by themselves; edits to
// the same lines open the compare panel. Either way the popup now edits the
// file's current version, so Apply writes without a conflict.
function mergeOutside(st, d) {
  const base = st.initial;
  const mine = st.ta.value;
  const theirs = d.block.start === 1 && d.block.text.startsWith(BOM) ? d.block.text.slice(1) : d.block.text;
  // Adopt the file's current version as what Apply replaces.
  st.full = d.full;
  st.data = { ...st.data, block: d.block, prev: d.prev, next: d.next, before: d.before, after: d.after };
  st.bom = d.block.start === 1 && d.block.text.startsWith(BOM);
  st.initial = theirs;
  st.applied = false;
  st.target = { kind: 'line', file: d.file, line: d.block.start };
  setLoc(st);
  showNav(st);

  const m = merge3(base, mine, theirs);
  if (!st.compareBox.hidden) {
    // A conflict is already open: bring the file's newest change in where
    // it doesn't clash, and keep judging conflicts against the text both
    // sides started from (st.cfBase), so an unsettled clash stays a clash
    // instead of being decided for the user by this second change.
    st.ta.value = resolveMine(m.hunks);
    markFresh(st, mine, base);
    showCompare(st);
    setMsg(st, 'The file changed again: its version is updated below and the conflicts are recomputed against your text.', 'warn');
  } else if (m.clean) {
    const caret = st.ta.selectionStart;
    st.ta.value = mergedText(m.hunks, THEIRS);
    st.ta.setSelectionRange(Math.min(caret, st.ta.value.length), Math.min(caret, st.ta.value.length));
    hideCompare(st);
    setMsg(st, 'The file changed here too (for example by Claude); its change is merged into your edit (marked). Apply to save both.');
    markText(st, mine, st.ta.value);
    flash(st);
  } else {
    // Like git: take the file's change wherever it does not clash, keep the
    // user's text where it does, and show the clashes side by side.
    st.cfBase = base;
    st.ta.value = resolveMine(m.hunks);
    markFresh(st, mine, base);
    showCompare(st);
    setMsg(st, 'The file changed the same lines you are editing (marked in both boxes). Edit yours, or choose below.', 'warn');
  }
  updateButton(st);
  renderPreview(st);
}

const THEIRS = 'version now in the file';

// markText marks, inside the edit box, what changed from before to after:
// added or changed words get a yellow background, and a red bar stands
// where words were removed (hover the box to see which). A textarea cannot
// colour its own text, so the marks are drawn on a layer behind it laid out
// exactly like it; they fade after a few seconds or on the next keystroke.
function markText(st, before, after) {
  const { added, removed } = wordChanges(before, after);
  const layer = st.hlLayer;
  clearMarks(st);
  if (!added.length && !removed.length) return;
  const ev = [
    ...added.map(([s, e]) => ({ at: s, end: e, kind: 'add' })),
    ...removed.map((r) => ({ at: r.at, kind: 'del', text: r.text })),
  ].sort((x, y) => x.at - y.at || (x.kind === 'del' ? -1 : 1));
  let pos = 0;
  for (const e of ev) {
    if (e.at < pos) continue; // overlapping: skip
    layer.append(after.slice(pos, e.at));
    if (e.kind === 'add') {
      layer.append(el('mark', 'pp-hl-add', after.slice(e.at, e.end)));
      pos = e.end;
    } else {
      layer.append(el('span', 'pp-hl-del'));
      pos = e.at;
    }
  }
  layer.append(after.slice(pos), '\n');
  if (removed.length) {
    st.ta.title = `Removed: ${removed.map((r) => `“${r.text}”`).join(', ')}`;
  }
  syncLayer(st);
  layer.hidden = false;
  st.markTimer = setTimeout(() => {
    layer.classList.add('pp-hl-fading');
    st.markTimer = setTimeout(() => clearMarks(st), 1500);
  }, 4000);
}

function clearMarks(st) {
  clearTimeout(st.markTimer);
  st.hlLayer.hidden = true;
  st.hlLayer.classList.remove('pp-hl-fading');
  st.hlLayer.textContent = '';
  st.ta.title = '';
}

// syncLayer puts the mark layer exactly over the textarea's text area.
function syncLayer(st) {
  const ta = st.ta, layer = st.hlLayer;
  layer.style.top = `${ta.offsetTop + ta.clientTop}px`;
  layer.style.left = `${ta.offsetLeft + ta.clientLeft}px`;
  layer.style.width = `${ta.clientWidth}px`;
  layer.style.height = `${ta.clientHeight}px`;
  layer.scrollTop = ta.scrollTop;
  layer.scrollLeft = ta.scrollLeft;
  const ln = st.lnLayer;
  if (ln) {
    for (const k of ['top', 'left', 'width', 'height']) ln.style[k] = layer.style[k];
    ln.scrollTop = ta.scrollTop;
  }
}

// ---------- line numbers (popup only) ----------

// numberLines fills box with one block per line of text, its file line
// number drawn left of it (::before), the text itself invisible: laid out
// like the text it sits behind, so a wrapped line keeps its one number.
// host gets --ln, the gutter width, which the text boxes pad by.
function numberLines(box, text, start, host) {
  const lines = text.split('\n');
  host.style.setProperty('--ln', `${Math.max(2, String(start + lines.length - 1).length)}ch`);
  host.classList.add('pp-numbered');
  box.replaceChildren(...lines.map((l, i) => {
    const d = el('div', '', l || ' ');
    d.dataset.n = start + i;
    return d;
  }));
}

// drawLines numbers the edit box from the block's first line in the file.
function drawLines(st) {
  const start = (st.data && st.data.block && st.data.block.start) || 1;
  const text = st.ta.value;
  const key = `${start}\n${text}`;
  if (st.lnKey !== key) {
    st.lnKey = key;
    numberLines(st.lnLayer, text, start, st.taWrap);
  }
  syncLayer(st);
}

function flash(st) {
  for (const box of [st.preview]) {
    box.classList.remove('pp-updated');
    void box.offsetWidth; // restart the animation
    box.classList.add('pp-updated');
  }
}

// ---------- conflicts (both changed the same lines) ----------

// showCompare opens the compare panel for the clash between the popup's text
// and the file's (st.initial), both descended from st.cfBase. Like a git
// conflict, the clashing lines are tinted in both boxes (yours red, the
// file's green), with the words that differ marked darker. The panel and the
// edit box share the popup half and half; the preview is below (scroll).
function showCompare(st) {
  const opening = st.compareBox.hidden;
  st.compareBox.hidden = false;
  st.root.classList.add('pp-conflict-mode');
  refreshConflict(st);
  layoutConflict(st);
  // Flash on opening and on every later change of the file, so a new
  // version never slips in unnoticed: the panel, the preview, and the
  // conflict marks in both boxes.
  flash(st);
  for (const box of [st.compareBox, st.hlLayer, st.compareText]) {
    const cls = box === st.compareBox ? 'pp-updated' : 'pp-cf-pulse';
    box.classList.remove(cls);
    void box.offsetWidth; // restart the animation
    box.classList.add(cls);
  }
  const first = st.compareText.querySelector('.pp-cf-line');
  if (first && (opening || !visibleIn(st.compareText, first))) {
    st.compareText.scrollTop += first.getBoundingClientRect().top - st.compareText.getBoundingClientRect().top - 20;
  }
}

function visibleIn(box, node) {
  const b = box.getBoundingClientRect(), n = node.getBoundingClientRect();
  return n.bottom > b.top && n.top < b.bottom;
}

// refreshConflict recomputes the clash from the current edit box (it
// changes as the user resolves it) and redraws the marks in both boxes.
function refreshConflict(st) {
  // A repaint while typing must not replay the arrival pulse (showCompare
  // adds it back after repainting when the file really changed).
  st.hlLayer.classList.remove('pp-cf-pulse');
  st.compareText.classList.remove('pp-cf-pulse');
  const mine = st.ta.value;
  const theirs = st.initial;
  const m = openConflicts(mine, theirs);
  st.compareMerge = m;
  const cl = conflictLines(m.hunks);
  const mineRanges = { lines: [], words: [] };
  const theirsRanges = { lines: [], words: [] };
  for (const c of cl) {
    const mb = c.mineText.join('\n'), tb = c.theirsText.join('\n');
    const m0 = lineOffset(mine, c.mine[0]), t0 = lineOffset(theirs, c.theirs[0]);
    if (c.mineText.length) mineRanges.lines.push([m0, m0 + mb.length]);
    if (c.theirsText.length) theirsRanges.lines.push([t0, t0 + tb.length]);
    for (const [s, e] of wordChanges(tb, mb).added) mineRanges.words.push([m0 + s, m0 + e]);
    for (const [s, e] of wordChanges(mb, tb).added) theirsRanges.words.push([t0 + s, t0 + e]);
  }
  // Yellow: what the file's latest change brought in where it does not clash
  // (markFresh), in both boxes; the clashes keep their red / green.
  const outside = (rs, lines) => rs.filter(([s, e]) => !lines.some(([a, b]) => s < b && e > a));
  mineRanges.fresh = outside(st.freshMine || [], mineRanges.lines);
  theirsRanges.fresh = outside(st.freshTheirs || [], theirsRanges.lines);
  st.compareLabel.textContent = cl.length
    ? `Version now in the file (for example Claude’s edit) — ${cl.length} conflicting part${cl.length > 1 ? 's' : ''} marked`
    : 'Version now in the file — no conflicting lines left';
  clearMarks(st);
  paint(st.hlLayer, mine, mineRanges, 'mine');
  st.hlLayer.append('\n');
  syncLayer(st);
  st.hlLayer.hidden = !cl.length && !mineRanges.fresh.length;
  st.compareText.textContent = '';
  paint(st.compareText, theirs, theirsRanges, 'theirs');
  if (st.lnLayer) { // popup: number the file's version like the edit box
    const ln = el('div', 'pp-ln');
    ln.setAttribute('aria-hidden', 'true');
    numberLines(ln, theirs, (st.data && st.data.block && st.data.block.start) || 1, st.compareText);
    st.compareText.append(ln);
  }
}

// paint appends text to box with conflict lines and differing words wrapped
// in spans (classes pp-cf-line / pp-cf-word plus pp-cf-<side>).
function paint(box, text, { lines, words, fresh = [] }, side) {
  const cuts = new Set([0, text.length]);
  for (const [s, e] of [...lines, ...words, ...fresh]) { cuts.add(s); cuts.add(e); }
  const pts = [...cuts].filter((p) => p >= 0 && p <= text.length).sort((a, b) => a - b);
  const inAny = (rs, a, b) => rs.some(([s, e]) => a >= s && b <= e);
  for (let i = 0; i + 1 < pts.length; i++) {
    const [a, b] = [pts[i], pts[i + 1]];
    const seg = text.slice(a, b);
    const line = inAny(lines, a, b), word = inAny(words, a, b), fr = inAny(fresh, a, b);
    if (!line && !word && !fr) { box.append(seg); continue; }
    box.append(el('span', `pp-cf-${side}${line ? ' pp-cf-line' : ''}${word ? ' pp-cf-word' : ''}${fr ? ' pp-cf-fresh' : ''}`, seg));
  }
}

function lineOffset(text, line) {
  let off = 0;
  for (let i = 0; i < line; i++) {
    const j = text.indexOf('\n', off);
    if (j < 0) return text.length;
    off = j + 1;
  }
  return off;
}

// layoutConflict gives the edit box and the compare panel half of the popup
// each (growing the popup if needed); the preview stays below, by scrolling.
function layoutConflict(st) {
  if (st.compareBox.hidden) return;
  const root = st.root;
  if (!root.style.height) {
    st.autoHeight = true;
    root.style.height = `${Math.round(Math.min(innerHeight - 16, Math.max(root.offsetHeight, innerHeight * 0.85)))}px`;
    const top = root.offsetTop;
    if (top + root.offsetHeight > innerHeight - 8) root.style.top = `${Math.max(8, innerHeight - 8 - root.offsetHeight)}px`;
  }
  const body = st.body;
  const gap = 4;
  const fixed = st.before.offsetHeight + st.after.offsetHeight + st.compareLabel.offsetHeight
    + st.cmpActions.offsetHeight + 5 * gap + 14;
  const half = Math.max(70, Math.floor((body.clientHeight - fixed) / 2));
  st.taWrap.style.flex = 'none';
  st.taWrap.style.height = `${half}px`;
  st.compareText.style.height = `${half}px`;
  st.compareText.style.maxHeight = 'none';
  syncLayer(st);
}

function hideCompare(st) {
  st.compareBox.hidden = true;
  st.compareMerge = null;
  st.root.classList.remove('pp-conflict-mode');
  st.taWrap.style.flex = '';
  st.taWrap.style.height = '';
  st.compareText.style.height = '';
  st.compareText.style.maxHeight = '';
  if (st.autoHeight) { st.root.style.height = ''; st.autoHeight = false; }
  clearMarks(st);
}

function renderPreview(st) {
  if (st.previewOpen === false) return; // collapsed: rendered on expand
  st.preview.innerHTML = latexToHTML(st.ta.value); // escaped by latexToHTML
  if (window.renderMathInElement) {
    try {
      // Only the extracted math spans: a literal \$ in text must stay a dollar.
      for (const m of st.preview.querySelectorAll('.pv-math, .pv-display')) {
        window.renderMathInElement(m, { delimiters: DELIMITERS, throwOnError: false });
      }
    } catch (e) {
      console.error('interactex preview:', e);
    }
  }
}

function setMsg(st, text, kind) {
  st.msg.textContent = text || '';
  st.msg.className = `pp-msg${kind ? ` pp-${kind}` : ''}`;
}

// apply writes the buffer to the file. With andClose (the button) the popup
// closes afterwards; Ctrl+Enter keeps it open for more edits. Returns true
// when the file holds the buffer's text.
async function apply(st, andClose) {
  if (mustSettle(st)) return false;
  if (!st.data || st.busy || st.conflict) return false; // no block loaded yet
  if (!dirty(st)) {
    if (andClose && st.applied) close();
    return st.applied;
  }
  st.busy = true;
  updateButton(st);
  setMsg(st, 'Applying…');
  const b = st.data.block;
  const value = st.ta.value;
  let text = value;
  if (st.bom && !text.startsWith(BOM)) text = BOM + text; // keep the file's BOM
  let ok = false;
  try {
    const r = await postJSON('/save', { file: st.data.file, start: b.start, end: b.end, original: b.text, text });
    if (current !== st) return false;
    if (r.status === 204) {
      ok = true;
      hideCompare(st);
      // The file now holds what the server wrote (one trailing newline is
      // dropped; empty text deletes the lines): that is the new original.
      const written = text.replace(/\r?\n$/, '');
      const oldLen = b.end - b.start + 1;
      const newLen = written === '' || written === BOM ? 0 : written.split('\n').length;
      if (st.data.next) st.data.next.line += newLen - oldLen; // lines below moved
      if (st.full !== null) { // keep the file snapshot in step with our write
        const all = st.full.split('\n');
        all.splice(b.start - 1, oldLen, ...(newLen ? written.split('\n') : []));
        st.full = all.length ? all.join('\n') : '';
      }
      st.initial = value.replace(/\r?\n$/, '');
      if (st.ta.value === value) st.ta.value = st.initial;
      st.applied = true;
      if (written === '' || written === BOM) {
        st.gone = true; // block deleted: nothing left to edit here
        st.ta.readOnly = true;
        st.data.block = { start: b.start, end: b.start, text: '' };
        setMsg(st, 'Deleted. Use ▲ / ▼ to move on, or Esc to close.');
      } else {
        st.data.block = { start: b.start, end: b.start + written.split('\n').length - 1, text: written };
        setMsg(st, '');
      }
      setLoc(st);
      if (andClose) close();
    } else if (r.status === 409) {
      st.conflict = true;
      st.conflictBox.hidden = false;
      setMsg(st, '');
    } else if (r.status === 503) {
      setMsg(st, 'File busy (another program has it open). Try Apply again.', 'warn');
    } else {
      setMsg(st, `Could not apply: ${(r.data && r.data.error) || `HTTP ${r.status}`}`, 'err');
    }
  } catch (e) {
    setMsg(st, `Could not apply: ${e.message}`, 'err');
  } finally {
    st.busy = false;
    if (current === st) updateButton(st);
  }
  return ok;
}

// step moves the popup to the previous (dir -1) or next (dir 1) block. It
// refuses while there are unapplied edits and points at Ctrl+Enter instead.
async function step(st, dir) {
  if (mustSettle(st)) return;
  if (!st.data || st.busy) return;
  if (dirty(st)) {
    st.hintApply.classList.remove('flash');
    void st.hintApply.offsetWidth; // restart the animation
    st.hintApply.classList.add('flash');
    return;
  }
  const to = dir < 0 ? st.data.prev : st.data.next;
  if (!to) return; // start / end of the file
  const line = to.line;
  setMsg(st, '');
  try {
    const data = await lookup({ kind: 'line', file: st.data.file, line });
    if (current !== st) return;
    st.conflict = false;
    st.conflictBox.hidden = true;
    st.mineBox.hidden = true;
    st.target = { kind: 'line', file: st.data.file, line };
    showBlock(st, data);
    snapshot(st);
    st.ta.focus();
  } catch (e) {
    setMsg(st, e.message, 'err');
  }
}

async function reload(st) {
  const mine = st.ta.value;
  setMsg(st, 'Reloading…');
  try {
    const data = await lookup(st.target);
    if (current !== st) return;
    showBlock(st, data);
    snapshot(st);
    st.mine.value = mine;
    st.mineBox.hidden = false;
    st.conflict = false;
    st.conflictBox.hidden = true;
    updateButton(st);
    setMsg(st, 'Reloaded. Your text is kept below to copy from.');
    if (!st.moved) place(st.root, st.target);
  } catch (e) {
    setMsg(st, e.message, 'err');
  }
}

// dragging calls move(start, dx, dy) while the pointer is dragged from el
// (when ok(event) allows it), with start = begin() taken at pointerdown.
function dragging(el, ok, begin, move, end) {
  el.addEventListener('pointerdown', (e) => {
    if (e.button !== 0 || !ok(e)) return;
    e.preventDefault();
    const s = begin();
    const x0 = e.clientX, y0 = e.clientY;
    el.setPointerCapture(e.pointerId);
    document.body.classList.add('pp-dragging');
    const onMove = (ev) => move(s, ev.clientX - x0, ev.clientY - y0);
    const onUp = () => {
      el.removeEventListener('pointermove', onMove);
      el.removeEventListener('pointerup', onUp);
      el.removeEventListener('pointercancel', onUp);
      document.body.classList.remove('pp-dragging');
      if (end) end();
    };
    el.addEventListener('pointermove', onMove);
    el.addEventListener('pointerup', onUp);
    el.addEventListener('pointercancel', onUp);
  });
}

// mustSettle: while the file's version is shown (an open conflict), Apply,
// Cancel/Close, ▲/▼ and their keys do nothing; instead the three ways to
// settle it flash so the user sees what to do first.
function mustSettle(st) {
  if (!st || !st.compareBox || st.compareBox.hidden) return false;
  for (const b of st.cmpButtons) {
    b.classList.remove('pp-settle');
    void b.offsetWidth; // restart the animation
    b.classList.add('pp-settle');
  }
  return true;
}

async function open(target) {
  if (mustSettle(current)) return;
  if (current && dirty(current) && !current.conflict) {
    current.ta.focus(); // don't throw away unapplied typing by accident
    current.hintApply.classList.remove('flash');
    void current.hintApply.offsetWidth;
    current.hintApply.classList.add('flash');
    return;
  }
  close();
  const root = el('div', 'popup');
  const saved = getWidth();
  if (saved >= 320) root.style.width = `${Math.min(saved, innerWidth - 16)}px`;
  const st = { root, target, busy: false, conflict: false, initial: '', moved: false, applied: false, full: null };
  current = st;
  markBuild(st);

  const head = el('div', 'pp-head');
  head.title = 'Drag to move';
  st.loc = el('span', 'pp-loc', '…');
  const hint = el('span', 'pp-hint');
  st.hintApply = el('span', 'pp-hint-apply', 'Ctrl+Enter apply');
  st.hintApply.addEventListener('animationend', () => st.hintApply.classList.remove('flash'));
  st.hintEsc = el('span', '', ' · Esc close');
  hint.append(st.hintApply, st.hintEsc);
  head.append(st.loc, el('span', 'grow'), hint);
  // The grey lines around the block are clickable: ▲ / ▼ moves the editor
  // to the previous / next block (only once the current edits are applied).
  // One row above and one below the edit box: the nearest line of text in
  // that direction (blank lines skipped), cut to one line with "…". Click it
  // or press Ctrl+Up / Ctrl+Down to move there (only once edits are applied).
  const ctxLine = (arrow, keys, title) => {
    const box = el('div', `pp-nav ${arrow === '▲' ? 'pp-prev' : 'pp-next'}`);
    box.title = title;
    const text = el('span', 'pp-nav-text');
    box.append(el('span', 'pp-arrow', arrow), text, el('span', 'pp-nav-key', keys));
    return [box, text];
  };
  [st.before, st.beforeText] = ctxLine('▲', 'Ctrl+↑', 'Go to the previous paragraph (Ctrl+Up)');
  st.ta = el('textarea', 'pp-text');
  st.ta.spellcheck = false;
  st.hlLayer = el('div', 'pp-hl pp-text');
  st.hlLayer.hidden = true;
  st.hlLayer.setAttribute('aria-hidden', 'true');
  st.lnLayer = el('div', 'pp-ln pp-text');
  st.lnLayer.setAttribute('aria-hidden', 'true');
  const taWrap = el('div', 'pp-ta-wrap');
  st.taWrap = taWrap;
  taWrap.append(st.lnLayer, st.hlLayer, st.ta);
  // Every way the box's text changes (typing, loading a block, merging an
  // outside edit, Keep/Take/Combine) renumbers it.
  const valueProp = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  Object.defineProperty(st.ta, 'value', {
    configurable: true,
    get() { return valueProp.get.call(this); },
    set(v) { valueProp.set.call(this, v); queueMicrotask(() => drawLines(st)); },
  });
  st.ta.addEventListener('input', () => drawLines(st));
  st.ta.addEventListener('scroll', () => {
    st.hlLayer.scrollTop = st.ta.scrollTop;
    st.lnLayer.scrollTop = st.ta.scrollTop;
  });
  new ResizeObserver(() => syncLayer(st)).observe(st.ta);
  [st.after, st.afterText] = ctxLine('▼', 'Ctrl+↓', 'Go to the next paragraph (Ctrl+Down)');
  st.before.addEventListener('click', () => step(st, -1));
  st.after.addEventListener('click', () => step(st, 1));

  st.conflictBox = el('div', 'pp-conflict');
  st.conflictBox.hidden = true;
  const reloadBtn = el('button', '', 'Reload');
  st.conflictBox.append(el('span', '', 'The file changed — reload this part'), reloadBtn);

  st.mineBox = el('div', 'pp-mine');
  st.mineBox.hidden = true;
  st.mine = el('textarea', 'pp-text');
  st.mine.readOnly = true;
  st.mine.rows = 3;
  st.mineBox.append(el('div', 'pp-label', 'Your version (copy from here)'), st.mine);

  // Compare panel: shown when the file changed the same lines as the
  // unapplied edits (see mergeOutside).
  st.compareBox = el('div', 'pp-compare');
  st.compareBox.hidden = true;
  st.compareText = el('div', 'pp-cmp-text');
  const cmpActions = el('div', 'pp-cmp-actions');
  st.cmpActions = cmpActions;
  const keepBtn = el('button', '', 'Keep mine');
  keepBtn.title = 'Keep your text where it clashes (the file’s other changes stay merged in)';
  const takeBtn = el('button', '', 'Take file’s');
  takeBtn.title = 'Drop your edits and use the version in the file';
  const combineBtn = el('button', '', 'Combine');
  combineBtn.title = 'Put both versions in the edit box, marked with % comment lines, to tidy up';
  cmpActions.append(keepBtn, takeBtn, combineBtn);
  st.cmpButtons = [keepBtn, takeBtn, combineBtn];
  for (const b of st.cmpButtons) b.addEventListener('animationend', () => b.classList.remove('pp-settle'));
  st.compareLabel = el('div', 'pp-label', '');
  st.compareBox.append(st.compareLabel, st.compareText, cmpActions);
  keepBtn.addEventListener('click', () => {
    hideCompare(st);
    setMsg(st, 'Keeping your version of the conflicting lines. Apply to save.');
    st.ta.focus();
  });
  takeBtn.addEventListener('click', () => {
    st.ta.value = st.initial;
    hideCompare(st);
    updateButton(st);
    renderPreview(st);
    setMsg(st, 'Using the version in the file.');
    st.ta.focus();
  });
  combineBtn.addEventListener('click', () => {
    st.ta.value = mergedText(st.compareMerge.hunks, THEIRS);
    hideCompare(st);
    updateButton(st);
    renderPreview(st);
    setMsg(st, 'Both versions are in the edit box between “% <<<<<<<” and “% >>>>>>>” lines. Tidy up, then Apply.');
    st.ta.focus();
  });

  st.preview = el('div', 'pp-preview');
  st.msg = el('div', 'pp-msg');
  const actions = el('div', 'pp-actions');
  const cancelBtn = el('button', '', 'Close');
  st.cancelBtn = cancelBtn;
  st.saveBtn = el('button', 'primary', 'Apply');
  st.saveBtn.disabled = true;
  actions.append(cancelBtn, st.saveBtn);

  // Preview header: click to collapse / expand (remembered).
  const pvToggle = el('div', 'pp-pv-toggle');
  const pvLabel = el('span', 'grow');
  const pvSign = el('span', 'pp-pv-sign');
  pvToggle.append(pvLabel, pvSign);
  const setPreviewOpen = (open) => {
    st.previewOpen = open;
    pvLabel.textContent = open ? 'Preview (approximate)' : 'Show Preview';
    pvSign.textContent = open ? '−' : '+';
    pvToggle.title = open ? 'Hide the preview' : 'Show the preview';
    st.preview.hidden = !open;
    if (open) renderPreview(st);
  };
  pvToggle.addEventListener('click', () => {
    setPreviewOpen(!st.previewOpen);
    setPref('preview', st.previewOpen ? '1' : '0');
    layoutConflict(st);
  });
  setPreviewOpen(getPref('preview') !== '0');

  const body = el('div', 'pp-body');
  st.body = body;
  st.taWrap = taWrap;
  body.append(st.before, taWrap, st.after, st.compareBox, st.conflictBox, st.mineBox,
    pvToggle, st.preview, st.msg);
  const grip = el('div', 'pp-grip');
  grip.title = 'Drag to resize';
  root.append(head, body, actions, grip);
  root.hidden = true;
  document.body.appendChild(root);

  // Drag the header to move the popup; drag the corner grip to resize it.
  dragging(head, (e) => !e.target.closest('button, a, input, textarea'), () => {
    const r = root.getBoundingClientRect();
    return { x: r.left, y: r.top };
  }, (s, dx, dy) => {
    const m = 8;
    root.style.left = `${Math.max(m, Math.min(s.x + dx, innerWidth - root.offsetWidth - m))}px`;
    root.style.top = `${Math.max(m, Math.min(s.y + dy, innerHeight - root.offsetHeight - m))}px`;
    st.moved = true;
  }, () => setPos(root.offsetLeft, root.offsetTop));
  dragging(grip, () => true, () => {
    const r = root.getBoundingClientRect();
    return { w: r.width, h: r.height, left: r.left, top: r.top };
  }, (s, dx, dy) => {
    root.style.width = `${Math.max(320, Math.min(s.w + dx, innerWidth - s.left - 8))}px`;
    root.style.height = `${Math.max(220, Math.min(s.h + dy, innerHeight - s.top - 8))}px`;
    st.autoHeight = false;
    layoutConflict(st);
  }, () => setWidth(Math.round(root.offsetWidth)));

  let timer = 0;
  st.ta.addEventListener('input', () => {
    if (!st.hlLayer.hidden) clearMarks(st); // offsets no longer match
    st.freshMine = null;
    updateButton(st);
    if (timer) return;
    timer = setTimeout(() => {
      timer = 0;
      renderPreview(st);
      if (!st.compareBox.hidden) refreshConflict(st);
    }, 150);
  });
  // Cancel / Esc close the popup; edits not yet applied are dropped with it.
  cancelBtn.addEventListener('click', () => { if (!mustSettle(st)) close(); });
  st.saveBtn.addEventListener('click', () => apply(st, true));
  reloadBtn.addEventListener('click', () => reload(st));
  st.onKey = (e) => {
    if (current !== st) return;
    if (e.key === 'Escape') { e.preventDefault(); if (!mustSettle(st)) close(); }
    else if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); apply(st, false); }
    else if ((e.key === 'ArrowUp' || e.key === 'ArrowDown') && (e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey) {
      e.preventDefault();
      step(st, e.key === 'ArrowUp' ? -1 : 1);
    }
  };
  document.addEventListener('keydown', st.onKey, true);

  try {
    const data = await lookup(target);
    if (current !== st) return;
    showBlock(st, data);
    snapshot(st);
  } catch (e) {
    if (current !== st) return;
    st.ta.hidden = true;
    st.saveBtn.disabled = true;
    st.loc.textContent = 'InteracTeX';
    setMsg(st, e.message, 'err');
  }
  root.hidden = false;
  place(root, target);
  if (!st.ta.hidden) st.ta.focus();
  // The double-click's word selection can land in the new popup; drop it.
  const sel = window.getSelection();
  if (sel && root.contains(sel.anchorNode) && !st.ta.contains(sel.anchorNode)) sel.removeAllRanges();
}

// A double-click on a page opens the editor there; single clicks and drags
// are left to the text layer, so text can be selected and copied.
viewer.addEventListener('dblclick', (e) => {
  if (e.button !== 0) return;
  const page = e.target.closest('.page');
  if (page) window.getSelection()?.removeAllRanges();
  if (!page || !tv.pageSizes.length) return;
  const p = tv.toPdfCoords(page, e.clientX, e.clientY);
  open({ kind: 'point', ...p, clientX: e.clientX, clientY: e.clientY });
});

tv.openEditor = (file, line) => open({ kind: 'line', file, line });
window.openEditor = tv.openEditor;

// Follow outside changes to the open popup's file: when a change is noticed
// (compiling) and again when the build finishes.
tv.statusListeners.push((s) => { if (current && s.state === 'compiling') track(current); });
tv.buildListeners.push(() => { if (current) { markBuild(current); track(current); } });
tv.unapplied.push((flash = true) => {
  if (!current || !dirty(current)) return false;
  if (!flash) return true;
  const st = current;
  for (const e of [st.hintApply, st.saveBtn]) {
    const cls = e === st.saveBtn ? 'apply-flash' : 'flash';
    e.classList.remove(cls);
    void e.offsetWidth; // restart the animation
    e.classList.add(cls);
  }
  st.saveBtn.addEventListener('animationend', () => st.saveBtn.classList.remove('apply-flash'), { once: true });
  return true;
});

// markBuild gives the popup a red edge while the document does not compile.
function markBuild(st) {
  st.root.classList.toggle('pp-build-failed', tv.buildFailed);
}

// Shared with the source view (source.js), which keeps the same fields on its
// own state: ta, hlLayer, markTimer, initial, compareLabel, compareText.
export { markText, clearMarks, syncLayer, refreshConflict, markFresh };

// markFresh notes, while a conflict is open, what the file's latest change
// brought in where it does not clash: the merged words in the edit box
// (from mineBefore to its text now) and the changed words in the file's
// version (from theirsBefore to st.initial). refreshConflict paints them
// yellow in both boxes; they go after a few seconds, or from the edit box
// as soon as the user types (offsets move).
function markFresh(st, mineBefore, theirsBefore) {
  st.freshMine = wordChanges(mineBefore, st.ta.value).added;
  st.freshTheirs = wordChanges(theirsBefore, st.initial).added;
  clearTimeout(st.freshTimer);
  st.freshTimer = setTimeout(() => {
    st.freshMine = st.freshTheirs = null;
    if (!st.compareBox.hidden) refreshConflict(st);
  }, 5000);
}
