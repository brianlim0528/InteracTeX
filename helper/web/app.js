// InteracTeX viewer: renders the helper's PDF with PDF.js, reloads on each
// build, draws fading change highlights and shows build problems.
import * as pdfjsLib from './vendor/pdfjs/pdf.min.mjs';

pdfjsLib.GlobalWorkerOptions.workerSrc = '/static/vendor/pdfjs/pdf.worker.min.mjs';

const $ = (id) => document.getElementById(id);
const viewer = $('viewer');
const ui = {
  spinner: $('spinner'), state: $('state'), message: $('message'),
  errorbar: $('errorbar'), errorToggle: $('errorbar-toggle'), problems: $('problems'),
  changes: $('changes'), chgLabel: $('chg-label'), engine: $('engine'),
  conn: $('conn'), build: $('build'), buildOk: $('build-ok'), buildBad: $('build-bad'),
  doc: $('doc'), docName: $('doc-name'), docMore: $('doc-more'), openFile: $('open-file'),
  zoomFit: $('zoom-fit'),
};

const FADE_MS = 10000;
const MIN_ZOOM = 0.3, MAX_ZOOM = 5;

let pagesEl = $('pages');
let doc = null;            // current PDFDocumentProxy
let docTask = null;        // its loading task (owns the worker-side document)
let loadedVersion = 0;     // version of the PDF on screen
let latestVersion = 0;     // newest version announced by the helper
let zoom = 1;              // multiplier of fit-width
let observer = null;
let chain = Promise.resolve();
let lastBuild = null;
let status = 'connecting';
let warning = '';          // standing notice from the helper (e.g. truncated scan)
let changeList = [];       // [{page, box, by}] changed while in the TeX view
let changeIdx = -1;
let visited = new Set();   // indexes of changeList stepped to with ‹ ›
let sinceBase = 0;         // PDF version seen before the TeX view, while its edits are not all built
let pageId = '';           // this page's id at the helper (for /unapplied)
let reportedDirty = null;  // what the helper last heard about unapplied edits
let othersDirty = 0;       // other windows of this viewer holding unapplied edits
const OTHERS_MSG = 'Another window of this viewer has unapplied edits: apply or discard them there first.';
let sessionGen = null;     // the helper's session number (changes when another main file is opened)
let live = [];             // highlights still fading: [{page, box, by, t0}]

// Public contract for editor.js (Task 10).
const tv = window.texview = {
  scale: 1,
  pageSizes: [], // [{w, h}] in PDF points, index = page - 1
  toPdfCoords(pageEl, clientX, clientY) {
    const r = pageEl.getBoundingClientRect();
    const page = Number(pageEl.dataset.page);
    const sz = tv.pageSizes[page - 1];
    return { page, x: (clientX - r.left) * sz.w / r.width, y: (clientY - r.top) * sz.h / r.height };
  },
  openEditor: null, // set by editor.js
  // Functions that return true (and flash their Apply) while an editor
  // holds unapplied edits; opening another main file waits for them.
  unapplied: [],
  buildListeners: [], // called with each build event (source view reloads)
  statusListeners: [], // called with each status event ({state, warning})
  // showBox scrolls the PDF to a SyncTeX box and flashes it (source -> PDF).
  showBox(page, b) {
    scrollToBox(page, b);
    addHighlight(page, b, 'nav');
  },
  // shownVersion is the PDF version on screen (the source view notes it
  // when it hides the PDF).
  get shownVersion() { return loadedVersion; },
  // buildFailed is true while the latest build failed (the popup edge turns red).
  get buildFailed() { return !!(lastBuild && !lastBuild.ok); },
  // markSince marks, in one colour whoever made them, everything that changed
  // since PDF version v was on screen (back from the source view). Edits
  // highlighted while the PDF was hidden are replaced by this one picture.
  // If the edits are not in the PDF yet (switched back before their build
  // finished, or the build failed), it asks again after each new PDF until
  // they are.
  markSince(v) {
    sinceBase = v;
    listChanges([]);
    return enqueue(markSinceNow);
  },
};

async function markSinceNow() {
  const v = sinceBase;
  if (!v) return;
  const res = await fetch('/since', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ version: v }),
  });
  if (!res.ok) { sinceBase = 0; return; } // too old to compare: nothing marked
  const d = await res.json();
  if (d.version !== loadedVersion) return; // a newer PDF is on its way: asked again once it is shown
  if (!d.pending) sinceBase = 0;
  if (!d.changes.length) return;
  for (const h of pagesEl.querySelectorAll('.hl:not(.hl-nav)')) h.remove();
  live = [];
  for (const c of d.changes) {
    for (const b of c.boxes || []) addHighlight(b.page, b, 'other');
  }
  listChanges(d.changes);
}

// Run async steps (PDF loads, highlight drawing) strictly in order.
function enqueue(fn) {
  chain = chain.then(fn).catch((e) => console.error('interactex:', e));
  return chain;
}

// ---------- rendering ----------

function fitScale(sizes) {
  const maxW = Math.max(...sizes.map((s) => s.w));
  const avail = Math.max(200, viewer.clientWidth - 32);
  return (avail / maxW) * zoom;
}

// Scroll anchor: the first page whose bottom is below the top of the view,
// plus how far into it the view starts.
function getAnchor() {
  const top = viewer.scrollTop;
  for (const el of pagesEl.children) {
    if (el.offsetTop + el.offsetHeight > top) {
      return { page: Number(el.dataset.page), frac: (top - el.offsetTop) / el.offsetHeight };
    }
  }
  return { page: 1, frac: 0 };
}

function restoreAnchor(a) {
  const el = pageEl(a.page) || pagesEl.lastElementChild;
  if (el) viewer.scrollTop = el.offsetTop + a.frac * el.offsetHeight;
}

function pageEl(n) {
  return pagesEl.querySelector(`.page[data-page="${n}"]`);
}

async function renderPage(el) {
  if (el._rendered) return;
  el._rendered = true;
  const page = await el._doc.getPage(Number(el.dataset.page));
  const dpr = window.devicePixelRatio || 1;
  const vp = page.getViewport({ scale: el._scale * dpr });
  const canvas = el.querySelector('canvas');
  canvas.width = Math.floor(vp.width);
  canvas.height = Math.floor(vp.height);
  await page.render({ canvas, viewport: vp }).promise;

  // Invisible text over the canvas, so a drag selects text and Ctrl+C copies.
  const tl = el.querySelector('.textLayer');
  await new pdfjsLib.TextLayer({
    textContentSource: page.streamTextContent(),
    container: tl,
    viewport: page.getViewport({ scale: el._scale }),
  }).render();
  const end = document.createElement('div');
  end.className = 'endOfContent';
  tl.appendChild(end);
}

// While a selection drag is in progress, .selecting stretches the
// endOfContent filler over the page so the selection doesn't jump.
document.addEventListener('mousedown', (e) => {
  const tl = e.target.closest && e.target.closest('.textLayer');
  if (tl) tl.classList.add('selecting');
});
document.addEventListener('mouseup', () => {
  for (const tl of document.querySelectorAll('.textLayer.selecting')) tl.classList.remove('selecting');
});

function makePages(d, sizes, scale) {
  const box = document.createElement('div');
  box.id = 'pages';
  sizes.forEach((sz, i) => {
    const el = document.createElement('div');
    el.className = 'page';
    el.dataset.page = String(i + 1);
    el.style.width = `${Math.floor(sz.w * scale)}px`;
    el.style.height = `${Math.floor(sz.h * scale)}px`;
    el.style.setProperty('--scale-factor', String(scale));
    el.style.setProperty('--user-unit', '1');
    el.style.setProperty('--total-scale-factor', String(scale));
    el.appendChild(document.createElement('canvas'));
    const tl = document.createElement('div');
    tl.className = 'textLayer';
    el.appendChild(tl);
    const ov = document.createElement('div');
    ov.className = 'overlay';
    el.appendChild(ov);
    el._doc = d;
    el._scale = scale;
    box.appendChild(el);
  });
  return box;
}

// show lays out d (a new PDF, or the same one at a new zoom), pre-renders
// the pages around the current scroll position off screen, then swaps.
async function show(d) {
  const anchor = getAnchor();
  const sizes = [];
  for (let i = 1; i <= d.numPages; i++) {
    const vp = (await d.getPage(i)).getViewport({ scale: 1 });
    sizes.push({ w: vp.width, h: vp.height });
  }
  const scale = fitScale(sizes);
  const box = makePages(d, sizes, scale);
  const first = Math.min(anchor.page, sizes.length);
  const pre = [first, first + 1].filter((n) => n <= sizes.length).map((n) => box.children[n - 1]);
  await Promise.all(pre.map(renderPage));

  if (observer) observer.disconnect();
  pagesEl.replaceWith(box);
  pagesEl = box;
  tv.scale = scale;
  // PDF points are 1/72 in, CSS pixels 1/96: 100% is the paper's real size.
  ui.zoomFit.textContent = `${Math.round(scale * 72 / 96 * 100)}%`;
  tv.pageSizes = sizes;
  restoreAnchor(anchor);
  observer = new IntersectionObserver((entries) => {
    for (const e of entries) if (e.isIntersecting) renderPage(e.target).catch(console.error);
  }, { root: viewer, rootMargin: '600px 0px' });
  for (const el of box.children) observer.observe(el);
}

async function load(version) {
  if (version < latestVersion || version <= loadedVersion) return; // superseded
  const res = await fetch(`/pdf?v=${version}`, { cache: 'no-store' });
  if (!res.ok) throw new Error(`GET /pdf: ${res.status}`);
  // The helper always serves its latest good PDF; the header says which
  // version that is, so change boxes are matched to the bytes on screen.
  const served = Number(res.headers.get('X-Texview-Version')) || version;
  if (served <= loadedVersion) return;
  if (served > latestVersion) latestVersion = served;
  const data = new Uint8Array(await res.arrayBuffer());
  const task = pdfjsLib.getDocument({ data });
  const d = await task.promise;
  await show(d);
  const oldTask = docTask;
  doc = d;
  docTask = task;
  loadedVersion = served;
  live = [];
  if (oldTask) oldTask.destroy();
  renderState();
  // Every change stepped to: the counter goes with the next build.
  if (changeList.length && visited.size === changeList.length) listChanges([]);
  // Edits made in the TeX view that were not built yet at the switch: count
  // them now that this PDF has them.
  if (sinceBase && !document.body.classList.contains('mode-source')) await markSinceNow();
}

// relayout re-lays the same PDF (zoom, resize) and redraws highlights that
// are still fading.
async function relayout() {
  if (!doc) return;
  await show(doc);
  const now = performance.now();
  live = live.filter((h) => now - h.t0 < FADE_MS);
  for (const h of live) addHighlight(h.page, h.box, h.by, h.t0);
}

// ---------- highlights ----------

// addHighlight draws a fading box; t0 (when it first appeared) lets a
// redraw after zoom continue the fade where it was.
function addHighlight(page, b, by, t0) {
  const el = pageEl(page);
  const sz = tv.pageSizes[page - 1];
  if (!el || !sz) return null;
  const isNew = t0 === undefined;
  if (isNew) t0 = performance.now();
  const left = FADE_MS - (performance.now() - t0);
  if (left <= 0) return null;
  const pad = 2; // points
  const hl = document.createElement('div');
  hl.className = `hl hl-${by === 'claude' || by === 'nav' ? by : 'other'}`;
  hl.style.left = `${((b.x - pad) / sz.w) * 100}%`;
  hl.style.top = `${((b.y - pad) / sz.h) * 100}%`;
  hl.style.width = `${((b.w + 2 * pad) / sz.w) * 100}%`;
  hl.style.height = `${((b.h + 2 * pad) / sz.h) * 100}%`;
  hl.style.opacity = String(left / FADE_MS);
  hl.style.transitionDuration = `${left}ms`;
  el.querySelector('.overlay').appendChild(hl);
  hl.getBoundingClientRect(); // commit the start state before fading
  requestAnimationFrame(() => { hl.style.opacity = '0'; });
  setTimeout(() => hl.remove(), left + 500);
  if (isNew && by !== 'nav') live.push({ page, box: b, by, t0 });
  return hl;
}

function boxVisible(page, b) {
  const el = pageEl(page);
  if (!el) return false;
  const sz = tv.pageSizes[page - 1];
  const r = el.getBoundingClientRect();
  const v = viewer.getBoundingClientRect();
  const top = r.top + (b.y / sz.h) * r.height;
  const bottom = top + (b.h / sz.h) * r.height;
  return bottom > v.top && top < v.bottom;
}

function scrollToBox(page, b) {
  const el = pageEl(page);
  if (!el) return;
  const sz = tv.pageSizes[page - 1];
  const y = el.offsetTop + (b.y / sz.h) * el.offsetHeight;
  viewer.scrollTo({ top: Math.max(0, y - viewer.clientHeight / 3), behavior: 'smooth' });
}

// drawChanges flashes what one build changed (highlights fade); the counter
// is separate (listChanges, filled only on a switch from the TeX view).
function drawChanges(c) {
  // Boxes belong to one PDF version: drop them if another one is shown
  // (a newer build superseded that version before it loaded).
  if (c.version !== undefined && c.version !== loadedVersion) return;
  const fresh = [];
  for (const b of c.boxes || []) {
    if (addHighlight(b.page, b, c.by)) fresh.push({ page: b.page, box: b });
  }
  if (fresh.length && !fresh.some((f) => boxVisible(f.page, f.box))) {
    scrollToBox(fresh[0].page, fresh[0].box);
  }
}

// listChanges fills the ‹ n changes › counter. Only a switch back from the
// TeX view does (markSince): builds while the PDF is on screen still glow
// but are not counted. The list stays until the next switch, or until the
// first build after you have stepped to every change.
function listChanges(changes) {
  changeList = [];
  for (const c of changes) {
    for (const b of c.boxes || []) changeList.push({ page: b.page, box: b, by: 'other' });
  }
  changeList.sort((a, b) => a.page - b.page || a.box.y - b.box.y);
  changeIdx = -1;
  visited = new Set();
  renderChanges();
}

function renderChanges() {
  const n = changeList.length;
  ui.changes.hidden = n === 0;
  const word = n === 1 ? 'change' : 'changes';
  ui.chgLabel.textContent = changeIdx >= 0 ? `${changeIdx + 1}/${n} ${word}` : `${n} ${word}`;
}

function jumpChange(step) {
  const n = changeList.length;
  if (!n) return;
  changeIdx = changeIdx < 0 ? (step > 0 ? 0 : n - 1) : (changeIdx + step + n) % n;
  const c = changeList[changeIdx];
  scrollToBox(c.page, c.box);
  addHighlight(c.page, c.box, c.by);
  visited.add(changeIdx);
  renderChanges();
}

// ---------- status, errors, messages ----------

function showMessage(html) {
  ui.message.hidden = !html;
  ui.message.innerHTML = html ? `<div class="box">${html}</div>` : '';
}

function esc(s) {
  return String(s).replace(/[&<>"']/g, (ch) => `&#${ch.charCodeAt(0)};`);
}

function renderState() {
  // Globe: is the viewer connected to the helper?
  const conn = status === 'disconnected' ? 'off' : status === 'connecting' ? 'wait' : 'on';
  ui.conn.className = `tb-ind conn-${conn}`;
  const connTip = { on: 'InteracTeX connected', off: 'InteracTeX disconnected', wait: 'Connecting to InteracTeX…' }[conn];
  ui.conn.dataset.tip = connTip;
  ui.conn.setAttribute('aria-label', connTip);
  // Build: spinner while compiling (or before the first build), green check
  // when the last build worked, red X when it failed.
  let icon, tip;
  if (status === 'compiling') [icon, tip] = ['spin', 'Compiling…'];
  else if (status === 'nolatex') [icon, tip] = ['bad', 'LaTeX not found'];
  else if (lastBuild && !lastBuild.ok) [icon, tip] = ['bad', 'Build failed (click for details)'];
  else if (lastBuild) [icon, tip] = ['ok', `Rendered successfully (${lastBuild.engine})`];
  else [icon, tip] = ['spin', status === 'disconnected' ? 'No build yet' : 'Waiting for the first build…'];
  ui.spinner.hidden = icon !== 'spin';
  // (SVG elements have no .hidden property: set the attribute)
  ui.buildOk.toggleAttribute('hidden', icon !== 'ok');
  ui.buildBad.toggleAttribute('hidden', icon !== 'bad');
  ui.build.dataset.tip = tip;
  ui.build.setAttribute('aria-label', tip);
  // A standing warning first; else a note about the build (an engine that
  // is not installed was replaced).
  const note = lastBuild && lastBuild.note;
  // The viewer stopped (Claude's session ended, or it was closed) while
  // this window holds unapplied edits: they exist only here now.
  const stranded = conn === 'off' && tv.unapplied.some((f) => f(false));
  const strandedMsg = 'InteracTeX stopped. Your unapplied edits are only in this window: copy them before closing it.';
  ui.state.textContent = stranded ? `⚠ ${strandedMsg}` : warning ? `⚠ ${warning}` : note ? `ⓘ ${note}` : '';
  ui.state.title = stranded ? strandedMsg : warning || note || '';
  ui.state.classList.toggle('stranded', stranded);

  if (status === 'nolatex') {
    showMessage(`<p><b>No LaTeX installation was found.</b></p>
      <p>InteracTeX needs MiKTeX or TeX Live on your PATH.</p>
      <p><a href="https://miktex.org/download" target="_blank" rel="noopener">Install MiKTeX</a>
      &nbsp;·&nbsp; <a href="https://www.tug.org/texlive/" target="_blank" rel="noopener">Install TeX Live</a></p>
      <p>Then restart the viewer.</p>`);
  } else if (!doc && lastBuild && !lastBuild.ok) {
    showMessage('<p><b>The document did not compile.</b></p><p>See the problems listed above.</p>');
  } else if (!doc) {
    showMessage(status === 'compiling' ? '<p>Compiling…</p>' : '<p>Waiting for the first build…</p>');
  } else {
    showMessage('');
  }
}

function renderProblems(b) {
  if (b.ok || status === 'nolatex') {
    ui.errorbar.hidden = true;
    ui.problems.hidden = true;
    return;
  }
  const probs = b.problems || [];
  const n = probs.length;
  ui.errorbar.hidden = false;
  // Says plainly that the bar opens the list (it is a button).
  const title = `⚠ Build failed — ${n} problem${n === 1 ? '' : 's'}` +
    (doc ? ' (showing the last successful version)' : '');
  ui.errorToggle.innerHTML = `<span>${esc(title)}</span>` +
    `<span class="eb-more">${ui.problems.hidden ? 'Show details ▾' : 'Hide details ▴'}</span>`;
  ui.errorToggle.setAttribute('aria-expanded', String(!ui.problems.hidden));
  ui.problems.innerHTML = '';
  for (const p of probs) {
    const li = document.createElement('li');
    const loc = p.file ? `${p.file}${p.line ? ':' + p.line : ''}` : '';
    li.innerHTML = `${loc ? `<span class="loc">${esc(loc)}</span>` : ''}${esc(p.msg)}`;
    if (p.file && p.line) {
      li.className = 'link';
      li.title = 'Edit this spot';
      li.insertAdjacentHTML('beforeend', '<span class="go">Edit this line ›</span>');
      li.addEventListener('click', () => tv.openEditor && tv.openEditor(p.file, p.line));
    }
    ui.problems.appendChild(li);
  }
}

// ---------- events ----------

function onBuild(b) {
  lastBuild = b;
  for (const f of tv.buildListeners) f(b);
  loadDoc(); // files may have been added or removed
  markEngines(b.installed);
  if (b.engine) ui.engine.value = b.engine;
  renderProblems(b);
  if (b.version > latestVersion) latestVersion = b.version;
  if (b.version > loadedVersion) enqueue(() => load(b.version));
  renderState();
}

function connect() {
  const es = new EventSource('/events');
  // The helper numbers its session; another number (another main file was
  // opened, from here or another window) means a different document: reload.
  es.addEventListener('session', (e) => {
    const d = JSON.parse(e.data);
    const g = d.gen;
    pageId = d.page || '';
    reportedDirty = null; // a new connection: tell it again
    if (sessionGen !== null && g !== sessionGen) location.reload();
    sessionGen = g;
    loadDoc();
  });
  es.addEventListener('status', (e) => {
    const st = JSON.parse(e.data);
    status = st.state;
    warning = st.warning || '';
    for (const f of tv.statusListeners) f(st);
    renderState();
    if (lastBuild) renderProblems(lastBuild);
  });
  es.addEventListener('build', (e) => onBuild(JSON.parse(e.data)));
  // Claude tried to close this viewer while it holds unapplied edits.
  es.addEventListener('flashApply', () => { tv.unapplied.some((f) => f()); });
  // How many other windows hold unapplied edits (the folder button waits).
  es.addEventListener('othersUnapplied', (e) => {
    othersDirty = JSON.parse(e.data).n || 0;
    if (!othersDirty && ui.state.textContent === OTHERS_MSG) ui.state.textContent = '';
  });
  es.addEventListener('changes', (e) => {
    const c = JSON.parse(e.data);
    enqueue(() => drawChanges(c));
  });
  es.onerror = () => {
    if (es.readyState !== EventSource.OPEN) {
      status = 'disconnected';
      renderState();
    }
  };
}

// ---------- toolbar ----------

// loadDoc shows the main file's name and how many other .tex files the
// project has: "main.tex (+2 more)"; hover lists them all.
async function loadDoc() {
  try {
    const res = await fetch('/files', { cache: 'no-store' });
    if (!res.ok) return;
    const d = await res.json();
    const name = d.main.split('/').pop();
    // Only the files the document uses (\input, \include, ...), not every .tex in the folder.
    const others = (d.used || [d.main]).filter((f) => f !== d.main && /\.tex$/i.test(f));
    $('doc-name-text').textContent = name;
    ui.docMore.hidden = !others.length;
    ui.docMore.textContent = `(+${others.length} more)`;
    const tip = others.length ? [`${d.main} (main)`, ...others].join('\n') : d.main;
    ui.docName.dataset.tip = tip;
    ui.docMore.dataset.tip = tip;
    document.title = `${name} — InteracTeX`;
  } catch {
    // keep what is shown
  }
}

// The folder button opens the system's file dialog (shown by the helper,
// which can see real paths) to choose another main .tex file.
ui.openFile.addEventListener('click', async () => {
  // Unapplied edits (TeX view or popup; the icon is grey): don't switch;
  // their Apply flashes.
  if (tv.unapplied.some((f) => f())) return;
  // ...or another window's: switching reloads every window, losing them.
  if (othersDirty) {
    ui.state.textContent = OTHERS_MSG;
    fetch('/flash-apply', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' }).catch(() => {});
    return;
  }
  ui.openFile.disabled = true;
  const tip = ui.openFile.dataset.tip;
  ui.openFile.dataset.tip = 'Choose a file in the dialog that opened…';
  try {
    const res = await fetch('/pick', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
    const d = await res.json().catch(() => ({}));
    if (res.status === 409 && d.unapplied) { ui.state.textContent = OTHERS_MSG; return; }
    if (!res.ok) throw new Error(d.error || `HTTP ${res.status}`);
    if (d.main && !d.same) location.reload();
  } catch (e) {
    ui.state.textContent = `Could not open another file: ${e.message}`;
  } finally {
    ui.openFile.disabled = false;
    ui.openFile.dataset.tip = tip;
  }
});

// The red X opens the problem list, like the error bar does.
ui.buildBad.addEventListener('click', () => {
  if (ui.errorbar.hidden) return;
  ui.problems.hidden = false;
  if (lastBuild) renderProblems(lastBuild);
});

ui.errorToggle.addEventListener('click', () => {
  ui.problems.hidden = !ui.problems.hidden;
  if (lastBuild) renderProblems(lastBuild);
});
$('chg-prev').addEventListener('click', () => jumpChange(-1));
$('chg-next').addEventListener('click', () => jumpChange(1));

function setZoom(z) {
  zoom = Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, z));
  enqueue(relayout);
}
$('zoom-in').addEventListener('click', () => setZoom(zoom * 1.2));
$('zoom-out').addEventListener('click', () => setZoom(zoom / 1.2));
$('zoom-fit').addEventListener('click', () => setZoom(1));

// markEngines greys out the engines the helper did not find on PATH (it
// checks before every build, so an install shows up on the next one).
function markEngines(installed) {
  if (!Array.isArray(installed)) return; // the helper could not tell
  for (const o of ui.engine.options) {
    const missing = !installed.includes(o.value);
    o.disabled = missing;
    o.textContent = missing ? `${o.value} (not installed)` : o.value;
  }
}

ui.engine.addEventListener('change', async () => {
  const engine = ui.engine.value.toLowerCase();
  try {
    const res = await fetch('/engine', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ engine }),
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
  } catch (e) {
    ui.state.textContent = `Could not switch engine: ${e.message}`;
    if (lastBuild && lastBuild.engine) ui.engine.value = lastBuild.engine;
  }
});

let resizeTimer = 0;
let lastWidth = viewer.clientWidth;
window.addEventListener('resize', () => {
  clearTimeout(resizeTimer);
  resizeTimer = setTimeout(() => {
    if (viewer.clientWidth !== lastWidth) {
      lastWidth = viewer.clientWidth;
      enqueue(relayout);
    }
  }, 150);
});

renderState();
connect();

// The folder icon greys out while an editor holds unapplied edits (clicking
// it then flashes their Apply instead of opening the dialog).
setInterval(() => {
  if (ui.openFile.disabled) return; // its dialog is open
  if (status === 'disconnected') renderState(); // edits made since then need the warning too
  const blocked = tv.unapplied.some((f) => f(false));
  // Tell the helper whether this page holds unapplied edits, so closing the
  // viewer (Claude's stop tool) can wait for them.
  if (pageId && blocked !== reportedDirty) {
    reportedDirty = blocked;
    fetch('/unapplied', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ page: pageId, dirty: blocked }),
    }).catch(() => { reportedDirty = null; });
  }
  ui.openFile.classList.toggle('blocked', blocked || othersDirty > 0);
  ui.openFile.dataset.tip = blocked ? 'Apply your edits first to open another file'
    : othersDirty ? 'Another window of this viewer has unapplied edits' : 'Open another main .tex file';
}, 250);

// Open in browser: the helper opens this viewer in the system's default
// browser (Chrome, Edge, ...) with a fresh one-time link.
$('open-browser').addEventListener('click', async () => {
  try {
    const res = await fetch('/browser', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
    const d = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(d.error || `HTTP ${res.status}`);
  } catch (e) {
    ui.state.textContent = `Could not open a browser: ${e.message}`;
  }
});

// Save PDF (button or Ctrl+S, anywhere in the viewer): the helper shows the
// system's "Save as" dialog and writes the PDF on screen there.
async function savePDF() {
  const btn = $('save-pdf');
  if (btn.disabled) return; // its dialog is open
  btn.disabled = true;
  try {
    const res = await fetch('/save-pdf', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
    const d = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(d.error || `HTTP ${res.status}`);
    ui.state.textContent = d.path ? `Saved ${d.path}` : '';
  } catch (e) {
    ui.state.textContent = `Could not save the PDF: ${e.message}`;
  } finally {
    btn.disabled = false;
  }
}
$('save-pdf').addEventListener('click', savePDF);
document.addEventListener('keydown', (e) => {
  if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 's') {
    e.preventDefault(); // not the browser's "save page"
    savePDF();
  }
}, true);

// Closing or reloading the window with unapplied edits loses them: the
// browser asks first.
window.addEventListener('beforeunload', (e) => {
  if (tv.unapplied.some((f) => f(false))) {
    e.preventDefault();
    e.returnValue = ''; // older browsers need this to show the question
  }
});
