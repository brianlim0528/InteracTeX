// InteracTeX source view: the toolbar's PDF / TeX switch swaps the PDF for an
// editor of the .tex source, keeping your place both ways via SyncTeX.
// Like the popup, edits are a buffer: Ctrl+Enter or Apply writes the whole
// file (guarded: 409 if it changed meanwhile); nothing is written otherwise.
import { markText, clearMarks, syncLayer, refreshConflict, markFresh } from './editor.js';
import { mergeParagraphs, resolveMine, text as mergedText } from './merge.js';

const tv = window.texview;
const $ = (id) => document.getElementById(id);
const viewer = $('viewer');
const ui = {
  source: $('source'), file: $('src-file'), state: $('src-state'), apply: $('src-apply'),
  hintApply: $('src-hint-apply'), warn: $('src-warn'), text: $('src-text'), gutter: $('src-gutter'),
  pdfBtn: $('view-pdf'), srcBtn: $('view-src'), hl: $('src-hl'), msg: $('src-msg'),
  compare: $('src-compare'), cmpLabel: $('src-cmp-label'), cmpText: $('src-cmp-text'),
  keep: $('src-keep'), take: $('src-take'), combine: $('src-combine'),
};
const BOM = '﻿';

const st = {
  mode: 'pdf',
  file: '',        // project-relative path shown
  block: null,     // {start: 1, end: n, text} as last read / applied
  bom: false,
  initial: '',     // text matching the file (without BOM)
  applied: false,  // the latest apply succeeded and nothing typed since
  busy: false,
  // fields shared with the popup's marking helpers (editor.js)
  ta: ui.text, hlLayer: ui.hl, markTimer: 0, compareLabel: ui.cmpLabel, compareText: ui.cmpText,
  compareBox: ui.compare,
  compareMerge: null,
};

async function postJSON(path, body) {
  const res = await fetch(path, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  });
  let data = null;
  try { data = await res.json(); } catch { /* 204 */ }
  return { status: res.status, data };
}

const dirty = () => st.block !== null && ui.text.value !== st.initial;

function render() {
  const d = dirty();
  const applied = st.applied && !d;
  ui.apply.textContent = applied ? '✓ Applied' : 'Apply';
  ui.apply.classList.toggle('applied', applied);
  ui.apply.disabled = st.busy || !d;
  ui.state.textContent = d ? 'Unapplied edits' : '';
  ui.state.className = d ? 'pending' : '';
}

function flashHint() {
  ui.hintApply.classList.remove('flash');
  void ui.hintApply.offsetWidth;
  ui.hintApply.classList.add('flash');
}
ui.hintApply.addEventListener('animationend', () => ui.hintApply.classList.remove('flash'));

let gutterN = 0;
function updateGutter() {
  const n = ui.text.value.split("\n").length;
  if (gutterN !== n) {
    gutterN = n;
    ui.gutter.textContent = Array.from({ length: n }, (_, i) => i + 1).join('\n') + '\n';
  }
  ui.gutter.scrollTop = ui.text.scrollTop;
}

const lineHeight = () => parseFloat(getComputedStyle(ui.text).lineHeight) || 18;

function lineStart(text, line) {
  let off = 0;
  for (let i = 1; i < line; i++) {
    const j = text.indexOf('\n', off);
    if (j < 0) return text.length;
    off = j + 1;
  }
  return off;
}

function goToLine(line) {
  const off = lineStart(ui.text.value, line);
  ui.text.focus({ preventScroll: true });
  ui.text.setSelectionRange(off, off);
  ui.text.scrollTop = Math.max(0, (line - 1) * lineHeight() - ui.text.clientHeight / 3);
  updateGutter();
}

// currentLine is the caret's line if it is on screen, else the line in the
// middle of the visible part.
function currentLine() {
  const lh = lineHeight();
  const first = Math.floor(ui.text.scrollTop / lh) + 1;
  const last = Math.floor((ui.text.scrollTop + ui.text.clientHeight) / lh);
  const caret = ui.text.value.slice(0, ui.text.selectionStart).split('\n').length;
  return caret >= first && caret <= last ? caret : Math.round((first + last) / 2);
}

async function loadFiles() {
  try {
    const res = await fetch('/files');
    const data = await res.json();
    const keep = ui.file.value;
    ui.file.textContent = '';
    // Only the files the document uses: the main file and everything it
    // pulls in (\input, \include, \subfile, \import, at any depth, and its
    // bibliography), not every .tex lying in the folder. A file open here
    // that is not one of them (say, reached from a build problem) stays.
    const files = data.used && data.used.length ? [...data.used] : [...data.files];
    if (st.file && !files.includes(st.file)) files.push(st.file);
    data.files = files;
    for (const f of files) {
      const o = document.createElement('option');
      o.value = f;
      o.textContent = f === data.main ? `${f} (main)` : f;
      ui.file.appendChild(o);
    }
    if (keep && data.files.includes(keep)) ui.file.value = keep;
    return data;
  } catch {
    return { main: '', files: [] };
  }
}

// load reads file into the editor (keepView: keep scroll and caret, for a
// reload after an outside change).
async function load(file, keepView) {
  const r = await postJSON('/file', { file });
  if (r.status !== 200) throw new Error((r.data && r.data.error) || `HTTP ${r.status}`);
  const top = ui.text.scrollTop;
  const sel = [ui.text.selectionStart, ui.text.selectionEnd];
  const same = st.file === r.data.file;
  st.file = r.data.file;
  st.block = r.data.block;
  st.bom = st.block.text.startsWith(BOM);
  st.initial = st.bom ? st.block.text.slice(1) : st.block.text;
  if (!(keepView && same)) st.applied = false;
  hideCompare();
  setMsg('');
  ui.text.value = st.initial;
  if (![...ui.file.options].some((o) => o.value === st.file)) await loadFiles();
  ui.file.value = st.file;
  if (keepView && same) {
    ui.text.scrollTop = top;
    ui.text.setSelectionRange(Math.min(sel[0], ui.text.value.length), Math.min(sel[1], ui.text.value.length));
  }
  hideWarn();
  updateGutter();
  render();
}

async function apply() {
  if (mustSettle()) return false;
  if (!dirty() || st.busy) return dirty() ? false : true;
  st.busy = true;
  render();
  const value = ui.text.value;
  const text = st.bom ? BOM + value : value;
  const b = st.block;
  try {
    const r = await postJSON('/save', { file: st.file, start: b.start, end: b.end, original: b.text, text });
    if (r.status === 204) {
      const written = text.replace(/\r?\n$/, '');
      st.initial = value.replace(/\r?\n$/, '');
      if (ui.text.value === value) ui.text.value = st.initial;
      st.block = { start: 1, end: Math.max(1, written.split('\n').length), text: written === BOM ? '' : written };
      st.applied = true;
      hideWarn();
      setMsg('');
      return true;
    }
    if (r.status === 409) {
      showWarn('The file changed outside this editor since you opened it.', [
        ['Reload (drops your edits here)', () => load(st.file)],
        ['Keep editing', hideWarn],
      ]);
    } else if (r.status === 503) {
      showWarn('File busy (another program has it open). Try Apply again.', [['OK', hideWarn]]);
    } else {
      showWarn(`Could not apply: ${(r.data && r.data.error) || `HTTP ${r.status}`}`, [['OK', hideWarn]]);
    }
    return false;
  } catch (e) {
    showWarn(`Could not apply: ${e.message}`, [['OK', hideWarn]]);
    return false;
  } finally {
    st.busy = false;
    render();
  }
}

function showWarn(text, buttons) {
  ui.warn.textContent = '';
  const span = document.createElement('span');
  span.textContent = text;
  ui.warn.appendChild(span);
  for (const [label, fn] of buttons) {
    const b = document.createElement('button');
    b.textContent = label;
    b.addEventListener('click', fn);
    ui.warn.appendChild(b);
  }
  ui.warn.hidden = false;
}
function hideWarn() { ui.warn.hidden = true; ui.warn.textContent = ''; }

// guard runs then() now if there are no unapplied edits; otherwise it asks
// first: apply and go on, drop them and go on, or stay.
function guard(what, then) {
  if (mustSettle()) return;
  if (!dirty()) return then();
  flashHint();
  showWarn(`Unapplied edits in ${st.file}.`, [
    [`Apply and ${what}`, async () => { if (await apply()) then(); }],
    [`Discard and ${what}`, () => { ui.text.value = st.initial; render(); hideWarn(); then(); }],
    ['Keep editing', () => { hideWarn(); ui.text.focus(); }],
  ]);
}

// ---------- switching views ----------

// pdfCenterSource asks SyncTeX which source line is at the middle of the
// PDF view.
async function pdfCenterSource() {
  const v = viewer.getBoundingClientRect();
  const x = v.left + v.width / 2;
  for (const dy of [0, -60, 60, -120, 120, -200, 200]) {
    const y = v.top + v.height / 2 + dy;
    const page = document.elementsFromPoint(x, y).map((e) => e.closest && e.closest('.page')).find(Boolean);
    if (!page || !tv.pageSizes.length) continue;
    // aim at the text column's left part, where lines start
    const r = page.getBoundingClientRect();
    const p = tv.toPdfCoords(page, r.left + r.width * 0.35, y);
    const res = await postJSON('/reverse', { page: p.page, x: p.x, y: p.y });
    if (res.status === 200) return { file: res.data.file, line: res.data.line };
  }
  return null;
}

async function showSource() {
  if (st.mode === 'source') return;
  const at = await pdfCenterSource();
  st.seenVersion = tv.shownVersion; // back in the PDF, changes since then are marked
  setMode('source');
  try {
    const files = await loadFiles();
    const file = (at && at.file) || st.file || files.main;
    if (!file) throw new Error('no source files found');
    await load(file);
    goToLine(at ? at.line : 1);
  } catch (e) {
    showWarn(`Could not open the source: ${e.message}`, [['OK', hideWarn]]);
  }
}

async function showPDF() {
  if (st.mode === 'pdf') return;
  guard('show the PDF', async () => {
    const line = currentLine();
    const file = st.file;
    setMode('pdf');
    tv.markSince(st.seenVersion);
    if (!file) return;
    const r = await postJSON('/forward', { file, line });
    if (r.status === 200 && r.data.boxes.length) {
      const b = r.data.boxes[0];
      tv.showBox(b.page, b);
    }
  });
}

function setMode(mode) {
  st.mode = mode;
  ui.source.hidden = mode !== 'source';
  document.body.classList.toggle('mode-source', mode === 'source');
  ui.pdfBtn.classList.toggle('on', mode === 'pdf');
  ui.srcBtn.classList.toggle('on', mode === 'source');
}

// ---------- events ----------

ui.srcBtn.addEventListener('click', showSource);
ui.pdfBtn.addEventListener('click', showPDF);
let refreshTimer = 0;
ui.text.addEventListener('input', () => {
  updateGutter();
  render();
  if (!ui.hl.hidden && !conflictOpen()) clearMarks(st); // offsets no longer match
  st.freshMine = null;
  if (conflictOpen() && !refreshTimer) {
    refreshTimer = setTimeout(() => { refreshTimer = 0; if (conflictOpen()) refreshConflict(st); }, 150);
  }
});
ui.text.addEventListener('scroll', () => { ui.gutter.scrollTop = ui.text.scrollTop; syncLayer(st); });
new ResizeObserver(() => syncLayer(st)).observe(ui.text);
ui.text.addEventListener('keydown', (e) => {
  if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); apply(); }
  else if (e.key === 'Tab' && !e.ctrlKey && !e.altKey && !e.metaKey) {
    // Tab indents (two spaces) instead of leaving the editor.
    e.preventDefault();
    if (!e.shiftKey) document.execCommand('insertText', false, '  ');
  }
});
ui.apply.addEventListener('click', apply);
ui.file.addEventListener('change', () => {
  const next = ui.file.value;
  ui.file.value = st.file; // stays until the guard lets us go
  guard('switch file', async () => {
    try {
      await load(next);
      goToLine(1);
    } catch (e) {
      showWarn(`Could not open ${next}: ${e.message}`, [['OK', hideWarn]]);
    }
  });
});

// ---------- outside changes (Claude, the popup, another editor) ----------

const THEIRS = 'version now in the file';

function setMsg(text, warn) {
  ui.msg.hidden = !text;
  ui.msg.textContent = text;
  ui.msg.className = warn ? 'warn' : '';
}

const conflictOpen = () => !ui.compare.hidden;

// mustSettle: while a clash is open, Apply, switching file or view and the
// problem links do nothing; the three ways to settle it flash instead.
function mustSettle() {
  if (!conflictOpen()) return false;
  for (const b of [ui.keep, ui.take, ui.combine]) {
    b.classList.remove('pp-settle');
    void b.offsetWidth; // restart the animation
    b.classList.add('pp-settle');
  }
  return true;
}
for (const b of [ui.keep, ui.take, ui.combine]) {
  b.addEventListener('animationend', () => b.classList.remove('pp-settle'));
}

// showCompare opens (or refreshes) the file's version under the editor, the
// clashing lines tinted in both (yours red, the file's green), everything
// flashing so a new version never slips in unnoticed.
function showCompare() {
  const opening = !conflictOpen();
  ui.compare.hidden = false;
  ui.source.classList.add('src-conflict');
  refreshConflict(st);
  syncLayer(st);
  for (const [box, cls] of [[ui.compare, 'pp-updated'], [ui.hl, 'pp-cf-pulse'], [ui.cmpText, 'pp-cf-pulse']]) {
    box.classList.remove(cls);
    void box.offsetWidth;
    box.classList.add(cls);
  }
  const first = ui.cmpText.querySelector('.pp-cf-line');
  if (first) {
    const b = ui.cmpText.getBoundingClientRect(), n = first.getBoundingClientRect();
    if (opening || n.bottom < b.top || n.top > b.bottom) ui.cmpText.scrollTop += n.top - b.top - 20;
  }
  const mark = ui.hl.querySelector('.pp-cf-line');
  if (opening && mark) {
    ui.text.scrollTop = Math.max(0, mark.offsetTop - ui.text.clientHeight / 3);
    syncLayer(st);
  }
}

function hideCompare() {
  if (!conflictOpen()) return;
  ui.compare.hidden = true;
  ui.source.classList.remove('src-conflict');
  st.compareMerge = null;
  clearMarks(st);
}

ui.keep.addEventListener('click', () => {
  hideCompare();
  setMsg('Keeping your version of the conflicting paragraphs. Apply to save.');
  ui.text.focus();
});
ui.take.addEventListener('click', () => {
  ui.text.value = st.initial;
  hideCompare();
  updateGutter();
  render();
  setMsg('Using the version in the file.');
  ui.text.focus();
});
ui.combine.addEventListener('click', () => {
  ui.text.value = mergedText(st.compareMerge.hunks, THEIRS);
  hideCompare();
  updateGutter();
  render();
  setMsg('Both versions are in the editor between “% <<<<<<<” and “% >>>>>>>” lines. Tidy up, then Apply.');
  ui.text.focus();
});

// follow picks up the file after each build (a save from here, the popup,
// Claude or another editor). With nothing unapplied it shows the new text,
// changed words marked. With unapplied edits, the file's changes to other
// paragraphs are merged in (marked); a paragraph both changed is a clash,
// shown side by side until settled.
let following = false;
async function follow() {
  if (st.mode !== 'source' || !st.file || st.busy || following) return;
  following = true;
  try {
    const r = await postJSON('/file', { file: st.file });
    if (r.status !== 200 || r.data.file !== st.file || st.busy) return;
    const bom = r.data.block.text.startsWith(BOM);
    const theirs = bom ? r.data.block.text.slice(1) : r.data.block.text;
    if (theirs === st.initial) return; // nothing new (e.g. our own Apply)
    const base = st.initial, mine = ui.text.value;
    const top = ui.text.scrollTop, left = ui.text.scrollLeft;
    const caret = ui.text.selectionStart;
    st.block = r.data.block;
    st.bom = bom;
    st.initial = theirs;
    st.applied = false;
    const put = (v) => {
      ui.text.value = v;
      ui.text.scrollTop = top;
      ui.text.scrollLeft = left;
      const c = Math.min(caret, v.length);
      ui.text.setSelectionRange(c, c);
    };
    if (mine === base && !conflictOpen()) {
      put(theirs);
      markText(st, mine, theirs);
      setMsg('The file changed (for example by Claude); the changes are marked.');
    } else {
      const m = mergeParagraphs(base, mine, theirs);
      put(resolveMine(m.hunks));
      if (conflictOpen()) {
        markFresh(st, mine, base);
        showCompare();
        setMsg('The file changed again: its version is updated below and the conflicts are recomputed against your text.', true);
      } else if (m.clean) {
        markText(st, mine, ui.text.value);
        setMsg('The file changed in other paragraphs; those changes are merged into your edits (marked). Apply to save both.');
      } else {
        markFresh(st, mine, base);
        showCompare();
        setMsg('The file changed a paragraph you are editing (marked in both). Edit yours, or choose below; Apply waits until then.', true);
      }
    }
    hideWarn();
    updateGutter();
    render();
  } catch {
    // keep what is shown; the next build tries again
  } finally {
    following = false;
  }
}
tv.buildListeners.push(() => {
  follow();
  if (st.mode === 'source') loadFiles(); // an \input may have been added or removed
});
tv.unapplied.push((flash = true) => {
  if (st.mode !== 'source' || !dirty()) return false;
  if (!flash) return true;
  flashHint();
  ui.apply.classList.remove('apply-flash');
  void ui.apply.offsetWidth; // restart the animation
  ui.apply.classList.add('apply-flash');
  return true;
});
ui.apply.addEventListener('animationend', () => ui.apply.classList.remove('apply-flash'));

render();

// In the source view, clicking a build problem jumps to its line here
// instead of opening the popup over the editor.
const openPopup = tv.openEditor;
tv.openEditor = (file, line) => {
  if (st.mode !== 'source') return openPopup && openPopup(file, line);
  if (file === st.file) return goToLine(line);
  guard('go to the problem', async () => {
    try {
      if (file !== st.file) await load(file);
      goToLine(line);
    } catch (e) {
      showWarn(`Could not open ${file}: ${e.message}`, [['OK', hideWarn]]);
    }
  });
};
