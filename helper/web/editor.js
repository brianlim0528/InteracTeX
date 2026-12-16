// texview click-to-edit popup: double-click the PDF -> SyncTeX reverse search ->
// edit that source block in place -> guarded save (409 = file changed).
import { latexToHTML, MATH_ENVS } from './preview.js';

const tv = window.texview;
const viewer = document.getElementById('viewer');

// The popup width is kept in a cookie, not localStorage: each helper runs on a
// new port (a new origin for storage), but cookies are shared across ports.
const WIDTH_KEY = 'texview_popup_width';
const getWidth = () => Number((document.cookie.match(new RegExp(`(?:^|; )${WIDTH_KEY}=(\\d+)`)) || [])[1]);
const setWidth = (w) => { document.cookie = `${WIDTH_KEY}=${w}; path=/; max-age=31536000; SameSite=Strict`; };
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
  if (r.status === 403) throw new Error('That text comes from a file outside the project folder, which texview cannot edit.');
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
  if (target.clientX !== undefined) {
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

function showBlock(st, data) {
  st.data = data;
  const b = data.block;
  st.bom = b.start === 1 && b.text.startsWith(BOM);
  const text = st.bom ? b.text.slice(1) : b.text;
  st.loc.textContent = `${data.file}:${b.start === b.end ? b.start : `${b.start}–${b.end}`}`;
  st.before.textContent = data.before.join('\n');
  st.before.hidden = data.before.length === 0;
  st.after.textContent = data.after.join('\n');
  st.after.hidden = data.after.length === 0;
  st.ta.value = text;
  st.initial = text;
  st.ta.rows = Math.min(18, Math.max(3, text.split('\n').length + 1));
  // Caret at the start of the clicked line.
  const lines = text.split('\n');
  let off = 0;
  for (let i = 0; i < Math.min(data.line - b.start, lines.length); i++) off += lines[i].length + 1;
  st.ta.setSelectionRange(off, off);
  renderPreview(st);
}

function renderPreview(st) {
  st.preview.innerHTML = latexToHTML(st.ta.value); // escaped by latexToHTML
  if (window.renderMathInElement) {
    try {
      // Only the extracted math spans: a literal \$ in text must stay a dollar.
      for (const m of st.preview.querySelectorAll('.pv-math, .pv-display')) {
        window.renderMathInElement(m, { delimiters: DELIMITERS, throwOnError: false });
      }
    } catch (e) {
      console.error('texview preview:', e);
    }
  }
}

function setMsg(st, text, kind) {
  st.msg.textContent = text || '';
  st.msg.className = `pp-msg${kind ? ` pp-${kind}` : ''}`;
}

async function save(st) {
  if (!st.data || st.busy || st.conflict) return; // no block loaded yet
  st.busy = true;
  st.saveBtn.disabled = true;
  setMsg(st, 'Saving…');
  const b = st.data.block;
  let text = st.ta.value;
  if (st.bom && !text.startsWith(BOM)) text = BOM + text; // keep the file's BOM
  try {
    const r = await postJSON('/save', { file: st.data.file, start: b.start, end: b.end, original: b.text, text });
    if (current !== st) return;
    if (r.status === 204) {
      close();
      return;
    }
    if (r.status === 409) {
      st.conflict = true;
      st.conflictBox.hidden = false;
      setMsg(st, '');
    } else if (r.status === 503) {
      setMsg(st, 'File busy (another program has it open). Try Save again.', 'warn');
    } else {
      setMsg(st, `Could not save: ${(r.data && r.data.error) || `HTTP ${r.status}`}`, 'err');
    }
  } catch (e) {
    setMsg(st, `Could not save: ${e.message}`, 'err');
  } finally {
    st.busy = false;
    st.saveBtn.disabled = st.conflict;
  }
}

async function reload(st) {
  const mine = st.ta.value;
  setMsg(st, 'Reloading…');
  try {
    const data = await lookup(st.target);
    if (current !== st) return;
    showBlock(st, data);
    st.mine.value = mine;
    st.mineBox.hidden = false;
    st.conflict = false;
    st.conflictBox.hidden = true;
    st.saveBtn.disabled = false;
    setMsg(st, 'Reloaded. Your text is kept below to copy from.');
    place(st.root, st.target);
  } catch (e) {
    setMsg(st, e.message, 'err');
  }
}

async function open(target) {
  if (current && current.ta.value !== current.initial && !current.conflict) {
    current.ta.focus(); // don't throw away unsaved typing
    return;
  }
  close();
  const root = el('div', 'popup');
  const saved = getWidth();
  if (saved >= 320) root.style.width = `${Math.min(saved, innerWidth - 16)}px`;
  const st = { root, target, busy: false, conflict: false, initial: '' };
  current = st;
  // The popup's width can be dragged (bottom-right corner); remember it.
  let shown = false;
  new ResizeObserver(() => {
    // (a closed popup is detached and measures 0: don't save that)
    if (shown && !root.hidden && root.isConnected && root.offsetWidth >= 320) {
      setWidth(Math.round(root.offsetWidth));
    }
  }).observe(root);

  const head = el('div', 'pp-head');
  st.loc = el('span', 'pp-loc', '…');
  head.append(st.loc, el('span', 'grow'), el('span', 'pp-hint', 'Ctrl+Enter save · Esc cancel'));
  st.before = el('pre', 'pp-ctx');
  st.ta = el('textarea', 'pp-text');
  st.ta.spellcheck = false;
  st.after = el('pre', 'pp-ctx');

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

  st.preview = el('div', 'pp-preview');
  st.msg = el('div', 'pp-msg');
  const actions = el('div', 'pp-actions');
  const cancelBtn = el('button', '', 'Cancel');
  st.saveBtn = el('button', 'primary', 'Save');
  actions.append(cancelBtn, st.saveBtn);

  root.append(head, st.before, st.ta, st.after, st.conflictBox, st.mineBox,
    el('div', 'pp-label', 'Preview (approximate)'), st.preview, st.msg, actions);
  root.hidden = true;
  document.body.appendChild(root);

  let timer = 0;
  st.ta.addEventListener('input', () => {
    if (timer) return;
    timer = setTimeout(() => { timer = 0; renderPreview(st); }, 150);
  });
  cancelBtn.addEventListener('click', close);
  st.saveBtn.addEventListener('click', () => save(st));
  reloadBtn.addEventListener('click', () => reload(st));
  st.onKey = (e) => {
    if (current !== st) return;
    if (e.key === 'Escape') { e.preventDefault(); close(); }
    else if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); save(st); }
  };
  document.addEventListener('keydown', st.onKey, true);

  try {
    const data = await lookup(target);
    if (current !== st) return;
    showBlock(st, data);
  } catch (e) {
    if (current !== st) return;
    st.ta.hidden = true;
    st.saveBtn.disabled = true;
    st.loc.textContent = 'texview';
    setMsg(st, e.message, 'err');
  }
  root.hidden = false;
  place(root, target);
  requestAnimationFrame(() => { shown = true; });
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
