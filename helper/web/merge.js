// InteracTeX three-way line merge for the popup: when the file's text of a
// block changes while the popup holds unapplied edits, base is the text both
// started from, mine the popup's text and theirs the file's new text.

// match aligns a to b along a longest common subsequence of lines:
// out[i] = index in b of a[i], or -1.
export function match(a, b) {
  const out = new Array(a.length).fill(-1);
  const n = a.length, m = b.length;
  if (n * m > 4_000_000) { // too big for the table: common prefix/suffix only
    let p = 0;
    while (p < n && p < m && a[p] === b[p]) { out[p] = p; p++; }
    let s = 0;
    while (s < n - p && s < m - p && a[n - 1 - s] === b[m - 1 - s]) { out[n - 1 - s] = m - 1 - s; s++; }
    return out;
  }
  const w = m + 1;
  const dp = new Uint32Array((n + 1) * w);
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      dp[i * w + j] = a[i] === b[j] ? dp[(i + 1) * w + j + 1] + 1 : Math.max(dp[(i + 1) * w + j], dp[i * w + j + 1]);
    }
  }
  for (let i = 0, j = 0; i < n && j < m;) {
    if (a[i] === b[j]) { out[i] = j; i++; j++; }
    else if (dp[(i + 1) * w + j] >= dp[i * w + j + 1]) i++;
    else j++;
  }
  return out;
}

const same = (x, y) => x.length === y.length && x.every((v, i) => v === y[i]);

// merge3 merges mine and theirs against base, line by line. Where only one
// side changed a stretch, that side wins; where both changed it differently,
// the stretch is a conflict. Returns {clean, hunks}: hunks are
// {ok: lines} or {mine: lines, theirs: lines}.
export function merge3(base, mine, theirs) {
  return merge3Units(base.split('\n'), mine.split('\n'), theirs.split('\n'));
}

// merge3Units is merge3 over any units (lines, or paragraphs: mergeParagraphs).
function merge3Units(b, x, y) {
  const mx = match(b, x), my = match(b, y);
  const hunks = [];
  let clean = true;
  // ok hunks also count the lines of theirs they stand for (y), so a
  // conflict can be found in theirs too (see conflictLines).
  const push = (lines, y) => {
    if (!lines.length && !y) return;
    const last = hunks[hunks.length - 1];
    if (last && last.ok) { last.ok.push(...lines); last.y += y; }
    else hunks.push({ ok: [...lines], y });
  };
  let i = 0, j = 0, k = 0;
  for (;;) {
    // next base line kept by both sides (a stable anchor)
    let s = i;
    while (s < b.length && !(mx[s] >= j && my[s] >= k)) s++;
    const js = s < b.length ? mx[s] : x.length;
    const ks = s < b.length ? my[s] : y.length;
    const cb = b.slice(i, s), cx = x.slice(j, js), cy = y.slice(k, ks);
    if (same(cx, cb)) push(cy, cy.length);
    else if (same(cy, cb) || same(cx, cy)) push(cx, cy.length);
    else if (cx.length === cb.length && cy.length === cb.length) {
      // Both changed this stretch but kept its line count (often edits on
      // neighbouring lines): settle it line by line.
      for (let q = 0; q < cb.length; q++) {
        if (cx[q] === cb[q] || cx[q] === cy[q]) push([cy[q]], 1);
        else if (cy[q] === cb[q]) push([cx[q]], 1);
        else { hunks.push({ mine: [cx[q]], theirs: [cy[q]] }); clean = false; }
      }
    } else { hunks.push({ mine: cx, theirs: cy }); clean = false; }
    if (s >= b.length) break;
    push([b[s]], 1);
    i = s + 1; j = js + 1; k = ks + 1;
  }
  return { clean, hunks };
}

// text joins merge3 hunks; conflicts are written with both versions inside
// LaTeX comment markers, so the file still compiles if they are left in.
export function text(hunks, theirsName) {
  const out = [];
  for (const h of hunks) {
    if (h.ok) out.push(...h.ok);
    else out.push('% <<<<<<< your version', ...h.mine, `% ======= ${theirsName}`, ...h.theirs, '% >>>>>>>');
  }
  return out.join('\n');
}

// wordChanges compares two texts word by word and returns what after added
// and where before's words were removed, as character offsets into after:
// {added: [[from, to]], removed: [{at, text}]}. Whitespace runs and
// LaTeX punctuation are their own tokens, so a changed word is marked alone.
export function wordChanges(before, after) {
  const tok = (s) => s.match(/\s+|[A-Za-z0-9À-￿]+|\\[A-Za-z]+|./gs) || [];
  const a = tok(before), b = tok(after);
  const m = match(a, b); // a index -> b index
  const offs = []; // char offset of each token of b
  let o = 0;
  for (const t of b) { offs.push(o); o += t.length; }
  offs.push(o);
  const inA = new Array(b.length).fill(false);
  for (const j of m) if (j >= 0) inA[j] = true;
  const added = [];
  for (let j = 0; j < b.length; j++) {
    if (inA[j] || /^\s+$/.test(b[j])) continue;
    const last = added[added.length - 1];
    // join with the previous mark when only whitespace lies between
    if (last && b.slice(lastEnd(last), j).every((t) => /^\s+$/.test(t))) last[1] = j + 1;
    else added.push([j, j + 1]);
  }
  function lastEnd(r) { return r[1]; }
  const removed = [];
  let pending = '';
  let nextB = 0; // b index the next kept token maps to
  for (let i = 0; i < a.length; i++) {
    if (m[i] >= 0) {
      if (pending.trim()) removed.push({ at: offs[m[i]], text: pending.trim() });
      pending = '';
      nextB = m[i] + 1;
    } else {
      pending += a[i];
    }
  }
  if (pending.trim()) removed.push({ at: offs[Math.min(nextB, b.length)], text: pending.trim() });
  // a removal right where something was added is a replacement: already marked
  const addedChars = added.map(([s, e]) => [offs[s], offs[e]]);
  return {
    added: addedChars,
    removed: removed.filter((r) => !addedChars.some(([s, e]) => r.at >= s && r.at <= e)),
  };
}

// resolve joins merge3 hunks taking "mine" for every conflict: the clean
// parts of theirs merged in, the clashing parts left as the user wrote them.
export function resolveMine(hunks) {
  const out = [];
  for (const h of hunks) out.push(...(h.ok || h.mine));
  return out.join('\n');
}

// conflictLines locates each conflict of merge3 hunks: its lines in the
// mine-resolved text (resolveMine) and in theirs, as 0-based [from, to).
export function conflictLines(hunks) {
  const out = [];
  let r = 0, t = 0;
  for (const h of hunks) {
    if (h.ok) { r += h.ok.length; t += h.y; continue; }
    out.push({ mine: [r, r + h.mine.length], theirs: [t, t + h.theirs.length], mineText: h.mine, theirsText: h.theirs });
    r += h.mine.length;
    t += h.theirs.length;
  }
  return out;
}

// openConflicts compares the edit box (mine) with the file (theirs) while a
// conflict is being settled: every place where they differ is open, whoever
// made the difference (a clash, a file change the user put back, or a line
// the user added or changed meanwhile), so the panel always shows exactly
// what Apply would change in the file. Returns hunks shaped like merge3's
// (ok hunks carry y, their line count in theirs), for conflictLines and text.
export function openConflicts(mine, theirs) {
  const x = mine.split('\n'), y = theirs.split('\n');
  const xy = match(x, y);
  const hunks = [];
  const ok = (lines, n) => {
    const last = hunks[hunks.length - 1];
    if (last && last.ok) { last.ok.push(...lines); last.y += n; } else hunks.push({ ok: [...lines], y: n });
  };
  let i = 0, j = 0;
  while (i < x.length || j < y.length) {
    if (i < x.length && xy[i] === j) { ok([x[i]], 1); i++; j++; continue; }
    const i0 = i, j0 = j;
    while (i < x.length && xy[i] < 0) i++;
    const j1 = i < x.length ? xy[i] : y.length;
    const cx = x.slice(i0, i), cy = y.slice(j0, j1);
    j = j1;
    hunks.push({ mine: cx, theirs: cy });
  }
  return { clean: !hunks.some((h) => !h.ok), hunks };
}

// paragraphs splits text into units for a paragraph-level merge: each run of
// non-blank lines is one unit (its lines joined by \n) and each blank line is
// a unit of its own, so joining the units with \n gives the text back. Blank
// lines inside display math (\[ … \], $$ … $$) do not split, as in the
// helper's paragraph finder (edit.BlockAt).
export function paragraphs(text) {
  const lines = text.split('\n');
  const inMath = displayMath(lines);
  const out = [];
  let cur = null;
  lines.forEach((l, i) => {
    if (!inMath[i] && l.trim() === '') { if (cur) out.push(cur.join('\n')); cur = null; out.push(l); return; }
    (cur ||= []).push(l);
  });
  if (cur) out.push(cur.join('\n'));
  return out;
}

// displayMath mirrors edit.displayMath in the helper: per line, whether it
// lies inside \[ … \] or $$ … $$ opened on an earlier line.
function displayMath(lines) {
  const inside = lines.map(() => false);
  let open = -1, dollar = false;
  lines.forEach((l, i) => {
    if (open >= 0 && i > open) inside[i] = true;
    for (let j = 0; j < l.length; j++) {
      const c = l[j];
      if (c === '\\' && j + 1 < l.length) {
        const n = l[j + 1];
        if (n === '[' && open < 0) { open = i; dollar = false; }
        else if (n === ']' && open >= 0 && !dollar) { inside[i] = false; open = -1; }
        j++;
        continue;
      }
      if (c === '%') break;
      if (c === '$' && l[j + 1] === '$') {
        if (open < 0) { open = i; dollar = true; } else if (dollar) { inside[i] = false; open = -1; }
        j++;
      }
    }
    if (open >= 0 && i - open > 40) { for (let k = open + 1; k <= i; k++) inside[k] = false; open = -1; }
  });
  return inside;
}

// mergeParagraphs merges like merge3 but by paragraph: changes in different
// paragraphs combine; both sides changing the same paragraph (even on
// different lines) is a clash. Hunks hold paragraphs, so resolveMine and
// text work on them as on lines.
export function mergeParagraphs(base, mine, theirs) {
  return merge3Units(paragraphs(base), paragraphs(mine), paragraphs(theirs));
}
