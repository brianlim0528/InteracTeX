// InteracTeX popup preview: turns a LaTeX snippet into HTML that reads roughly
// like the PDF. Math is left as LaTeX for KaTeX auto-render; the rest gets a
// small, safe subset of text-mode LaTeX. All source text is HTML-escaped
// before any markup is added, so the result is safe to assign to innerHTML.

export const MATH_ENVS = ['equation', 'align', 'gather', 'multline', 'alignat', 'flalign', 'eqnarray', 'split', 'CD'];

const esc = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

// Pull math out first so text rules (comments, ~, --, ...) never touch it.
// Returns the text with each math span replaced by \u0000<n>\u0000.
function extractMath(src, math) {
  let out = '';
  let i = 0;
  const envRe = new RegExp(`^\\\\begin\\{(${MATH_ENVS.join('|')})(\\*?)\\}`);
  const push = (raw, display) => {
    out += `\u0000${math.length}\u0000`;
    math.push({ raw, display });
  };
  while (i < src.length) {
    const rest = src.slice(i);
    let m;
    if (rest[0] === '\\' && (m = envRe.exec(rest))) {
      const end = `\\end{${m[1]}${m[2]}}`;
      const j = rest.indexOf(end);
      if (j >= 0) { push(rest.slice(0, j + end.length), true); i += j + end.length; continue; }
    }
    const pairs = [['$$', '$$', true], ['\\[', '\\]', true], ['\\(', '\\)', false], ['$', '$', false]];
    let matched = false;
    for (const [l, r, display] of pairs) {
      if (!rest.startsWith(l)) continue;
      let j = l.length;
      // find an unescaped closing delimiter
      for (;;) {
        j = rest.indexOf(r, j);
        if (j < 0 || rest[j - 1] !== '\\' || r[0] === '\\') break;
        j += 1;
      }
      if (j > 0 && (r !== '$' || j > l.length)) {
        push(rest.slice(0, j + r.length), display);
        i += j + r.length;
        matched = true;
      }
      break;
    }
    if (matched) continue;
    if (rest[0] === '\\' && rest.length > 1) { out += rest.slice(0, 2); i += 2; continue; } // keep \$, \\, ... intact
    out += rest[0];
    i += 1;
  }
  return out;
}

const stripComments = (s) => s.split('\n').map((l) => l.replace(/(^|[^\\])%.*$/, '$1')).join('\n');

// Commands with one {argument}, applied innermost-first so nesting works.
const WRAP = {
  textbf: ['<b>', '</b>'], textit: ['<i>', '</i>'], emph: ['<em>', '</em>'], textsl: ['<i>', '</i>'],
  texttt: ['<code>', '</code>'], underline: ['<u>', '</u>'], textsc: ['<span class="pv-sc">', '</span>'],
  textrm: ['', ''], textsf: ['<span class="pv-sf">', '</span>'], mbox: ['', ''], text: ['', ''],
  section: ['<h3>', '</h3>'], subsection: ['<h4>', '</h4>'], subsubsection: ['<h5>', '</h5>'],
  paragraph: ['<b>', '</b> '], chapter: ['<h2>', '</h2>'], title: ['<h2>', '</h2>'],
  footnote: ['<span class="pv-fn">(', ')</span>'], url: ['<code>', '</code>'],
};
const SYMBOLS = [
  [/\\(?:ldots|dots)\b\s?/g, '…'], [/---/g, '—'], [/--/g, '–'], [/``/g, '“'], [/''/g, '”'], [/`/g, '‘'],
  [/\\LaTeX\b\s?/g, 'LaTeX'], [/\\TeX\b\s?/g, 'TeX'], [/\\today\b\s?/g, new Date().toLocaleDateString()],
  [/\\([%$&#_{}])/g, '$1'], [/~/g, '&nbsp;'], [/\\,/g, '&thinsp;'], [/\\ /g, ' '],
];
// Commands that only set things up: hidden in the preview.
const HIDE = /\\(?:documentclass|usepackage|label|maketitle|tableofcontents|newpage|clearpage|noindent|centering|vspace\*?|hspace\*?|bibliographystyle|bibliography|input|include|author|date)\b(?:\[[^\]]*\])?(?:\{[^{}]*\})?/g;

function inline(s) {
  for (let k = 0; k < 6; k++) { // a few passes peel nested braces
    s = s.replace(/\\([a-zA-Z]+)\*?\{([^{}]*)\}/g, (all, cmd, arg) => {
      const w = WRAP[cmd];
      if (w) return w[0] + arg + w[1];
      if (cmd === 'cite' || cmd === 'citep' || cmd === 'citet') return `[${arg.split(',').map((x) => x.trim()).join(', ')}]`;
      if (cmd === 'ref' || cmd === 'eqref' || cmd === 'pageref' || cmd === 'autoref') return cmd === 'eqref' ? '(??)' : '??';
      if (cmd === 'begin' || cmd === 'end') return all;
      return all;
    });
  }
  for (const [re, to] of SYMBOLS) s = s.replace(re, to);
  return s;
}

// Lists and other environments, then paragraphs.
function blocks(s) {
  s = s.replace(/(<h\d>[^]*?<\/h\d>)/g, '\n\n$1\n\n');
  s = s.replace(/\\begin\{(itemize|enumerate|description)\}/g, (_, e) => (e === 'enumerate' ? '\u0001ol\u0001' : '\u0001ul\u0001'));
  s = s.replace(/\\end\{(itemize|enumerate|description)\}/g, (_, e) => (e === 'enumerate' ? '\u0001/ol\u0001' : '\u0001/ul\u0001'));
  s = s.replace(/\\item(?:\[([^\]]*)\])?\s*/g, (_, lab) => `\u0001li\u0001${lab ? `<b>${lab}</b> ` : ''}`);
  s = s.replace(/\\begin\{(center|flushleft|flushright|quote|quotation|abstract|document)\}|\\end\{(center|flushleft|flushright|quote|quotation|abstract|document)\}/g, '\n\n');
  s = s.replace(/\\\\(\[[^\]]*\])?/g, '<br>');
  const paras = s.split(/\n[ \t]*\n+/).map((p) => p.replace(/\s*\n\s*/g, ' ').trim()).filter(Boolean);
  let html = paras.map((p) => (/^<h\d>/.test(p) ? p : `<p>${p}</p>`)).join('');
  // turn list markers into tags; an item runs until the next marker
  html = html.replace(/\u0001(ol|ul)\u0001/g, '<$1>').replace(/\u0001\/(ol|ul)\u0001/g, '</li></$1>')
    .replace(/\u0001li\u0001/g, '</li><li>').replace(/<(ol|ul)>(\s*<\/p>)?\s*<\/li>/g, '<$1>');
  return html;
}

// latexToHTML returns safe HTML for src; math spans stay as their LaTeX
// source (escaped) inside .pv-math / .pv-display for KaTeX auto-render.
export function latexToHTML(src) {
  const math = [];
  let s = extractMath(src, math);
  s = stripComments(s);
  s = esc(s);
  s = s.replace(HIDE, '');
  s = inline(s);
  s = blocks(s);
  s = s.replace(/\u0000(\d+)\u0000/g, (_, n) => {
    const m = math[Number(n)];
    return m.display ? `<div class="pv-display">${esc(m.raw)}</div>` : `<span class="pv-math">${esc(m.raw)}</span>`;
  });
  // a display block inside <p> is invalid HTML; split the paragraph around it
  s = s.replace(/<p>([^]*?)<\/p>/g, (all, body) => (body.includes('<div') ? `<p>${body.replace(/<div class="pv-display">([^]*?)<\/div>/g, '</p><div class="pv-display">$1</div><p>')}</p>` : all))
    .replace(/<p>\s*<\/p>/g, '');
  return s;
}
