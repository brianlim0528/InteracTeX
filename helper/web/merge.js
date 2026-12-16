// texview three-way line merge for the popup: when the file's text of a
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
  const b = base.split('\n'), x = mine.split('\n'), y = theirs.split('\n');
  const mx = match(b, x), my = match(b, y);
  const hunks = [];
  let clean = true;
  const push = (lines) => {
    if (!lines.length) return;
    const last = hunks[hunks.length - 1];
    if (last && last.ok) last.ok.push(...lines);
    else hunks.push({ ok: [...lines] });
  };
  let i = 0, j = 0, k = 0;
  for (;;) {
    // next base line kept by both sides (a stable anchor)
    let s = i;
    while (s < b.length && !(mx[s] >= j && my[s] >= k)) s++;
    const js = s < b.length ? mx[s] : x.length;
    const ks = s < b.length ? my[s] : y.length;
    const cb = b.slice(i, s), cx = x.slice(j, js), cy = y.slice(k, ks);
    if (same(cx, cb)) push(cy);
    else if (same(cy, cb) || same(cx, cy)) push(cx);
    else { hunks.push({ mine: cx, theirs: cy }); clean = false; }
    if (s >= b.length) break;
    push([b[s]]);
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
