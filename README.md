# InteracTeX

Live, interactive LaTeX PDF preview for Claude Code. `/interactex main.tex`
(or just asking Claude to show the PDF) compiles your document and shows the
PDF in the desktop app's built-in Browser pane, beside the chat; in a terminal
you get a link to open in any browser.

[![Watch the 27-second demo](media/demo-cover.png)](media/demo.mp4)

*Click the picture to watch the demo (27 seconds, no sound).*

- **Live reload.** Whenever a `.tex`, `.bib`, `.sty` or `.cls` file in the
  project changes (edited by Claude, by you, or by another editor), InteracTeX
  recompiles and refreshes the PDF, keeping your scroll position.
- **Change highlights.** The regions that changed glow and fade out over
  about 10 seconds. Edits Claude made are tinted differently from other
  edits. The toolbar's "‹ N changes ›" appears when you switch from the TeX
  view back to the PDF: it counts what changed while you were in the TeX
  view and jumps between them (builds while the PDF is shown glow but are
  not counted). It goes away at the next switch, or with the first build
  after you have stepped to each change.
- **Toolbar.** On the left: a folder button that opens your system's file
  dialog to switch to another main `.tex` file, the main file's name (with
  "(+N more)" for the files it `\input`s or `\include`s; hover to list them),
  a globe that is green while the viewer is connected to InteracTeX (red when
  not), and the build state: a spinner while compiling, a green check when
  the last build worked, a red X when it failed (click it for the problems).
  On the right: the change counter, the PDF / TeX switch, zoom (the middle
  shows the zoom level; click it to fit the width) and the engine.
- **Select and copy.** Drag over the PDF to select text and copy it, as in any
  PDF viewer.
- **Double-click to edit.** Double-click any spot in the PDF and a small editor opens
  there with the LaTeX for that paragraph or environment, plus an approximate
  preview that reads like the PDF (paragraphs, headings, bold/italic, lists, and
  KaTeX for math). Edits stay in the editor until you apply them: **Apply**
  writes them to the file and closes; **Ctrl+Enter** writes them and keeps the
  editor open (the button turns green, "✓ Applied"). **Cancel** / **Esc** (shown as
  **Close** when nothing is unapplied) closes and drops anything not yet applied. Click the grey ▲ / ▼ lines above
  and below (the nearest text in that direction), or press Ctrl+↑ / Ctrl+↓, to
  move to the previous / next paragraph (apply first). Drag the
  top bar to move the editor and its bottom-right corner to resize it; InteracTeX
  remembers its width and position. Both the edit box and the file's version
  (below) show the file's line numbers.
- **Outside edits while the editor is open.** If Claude (or anything else) changes
  the paragraph you have open, the editor follows. Changed words are marked
  yellow in the edit box and a red bar shows where words were removed (hover
  the box to see them); the marks fade after a few seconds. With nothing
  unapplied it simply shows the new text. With unapplied edits, changes to
  other lines are merged into your text. Where both of you changed the same
  line it works like a git conflict: the file's version opens next to yours
  (each about half the editor; scroll down for the preview), the clashing
  lines are tinted in both (yours red, the file's green, differing words
  darker) and update as you edit: while the panel is open, every
  difference between your text and the file is marked, including lines you
  add or change meanwhile. If the file changes again meanwhile, its
  version is replaced at once, the conflicts are recomputed against your
  text and everything flashes again. Settle it by editing, or with **Keep mine**,
  **Take file's** or **Combine** (both versions between `% <<<<<<<` and
  `% >>>>>>>` comment lines). Until it is settled, Apply, Cancel, the ▲/▼
  rows and their keys are paused; trying them flashes those three buttons. Click the "Preview" line to collapse or show
  the preview.
- **PDF ⇄ TeX.** The PDF / TeX switch in the toolbar swaps the PDF for an editor
  of the .tex source (the file menu lists the files the document uses: the
  main file, everything it `\input`s or `\include`s at any depth, and its
  `.bib`) and back,
  keeping your place: the source opens at the line in the middle of the PDF
  view, and going back scrolls the PDF to the line you were on (outlined in
  blue) and marks in yellow everything that changed since you last saw the
  PDF, whoever changed it (‹ › step through them). Edits there work
  like the popup: **Ctrl+Enter** or **Apply** writes the file ("✓ Applied");
  switching away with unapplied edits asks whether to apply or discard them.
  Outside edits are followed like in the popup, but by paragraph: with nothing
  unapplied the new text is shown with the changes marked; with unapplied
  edits, changes to other paragraphs are merged in (marked), and a paragraph
  you both changed opens the file's version below the editor (Keep mine /
  Take file's / Combine; Apply and switching wait until it is settled).
- **Errors stay visible.** A failed build shows a red bar (and gives an open editor a red edge); **Show details** opens the
  problems (click one to edit that line) and keeps the last good PDF on screen.

## Requirements

- Claude Code: the desktop app (the viewer opens in its Browser pane) or a
  terminal session (you get a link for any browser), **version 2.1.347 or
  newer** (check with `claude --version`, update with `claude update`). On an
  older version the plugin installs but its code does not load: only the
  skill shows up, with no `/interactex` command and no viewer tools.
  `claude --debug` then logs `"tool.run" is not an event`.
- A LaTeX distribution on your `PATH`: [MiKTeX](https://miktex.org/download)
  or [TeX Live](https://www.tug.org/texlive/). InteracTeX runs `pdflatex`,
  `xelatex` or `lualatex`, `bibtex`/`biber` and `synctex` directly.
  It does not use `latexmk`, so **MiKTeX users don't need Perl**.
- Nothing else: the helper is a prebuilt binary in `bin/` for Windows (x64),
  macOS (Apple silicon and Intel) and Linux (x64). No Node, Python or Go.

## Install

At the prompt of a Claude Code terminal session:

```
/plugin install interactex --marketplace brianlim0528/InteracTeX
```

Answer `y` to add the marketplace, then pick a scope. From a shell:

```
claude plugin install interactex --marketplace brianlim0528/InteracTeX
```

In the desktop app, where `/plugin` does not run: click + next to the prompt
box, then Plugins, Add marketplace with `brianlim0528/InteracTeX`, then Add
plugin.

## Usage

```
/interactex main.tex     open the live viewer for main.tex
/interactex stop         stop the viewer(s)
/interactex stop force   stop even a viewer with unapplied edits
```

- **Or ask Claude.** "Show me the PDF of main.tex" or "close the viewer":
  the plugin gives Claude two tools, `open` and `stop`, and a skill that says
  how to use them. With the setting **Open the viewer** = "when I work on a
  LaTeX document", Claude opens it on its own as soon as it starts working on
  a document with you (default: only when you ask).
- **Several documents** each get their own viewer (one Browser pane tab each);
  `/interactex stop` closes them all, and Claude can close one.
- **How viewers end.** A viewer with no window showing it closes by itself:
  after 3 hours if you opened it (`/interactex`) or asked Claude for it, after
  10 minutes if Claude opened it on its own. Both times are
  [settings](#settings). Asking for an automatic
  viewer yourself gives it the longer time, and an unwatched automatic viewer
  is reused for the next document Claude opens on its own. Claude can list the
  running viewers (who opened each, how long it has had no window); one that
  closed for idleness appears in its next list once, marked closed. Claude
  does not close a viewer where you have unapplied edits: its Apply button
  flashes instead.
- **Save PDF:** the download button in the toolbar, or Ctrl+S (Cmd+S),
  asks where to save the PDF on screen.
- **Your own browser:** the arrow button at the right end of the viewer's
  toolbar opens it in your default browser (Chrome, Edge, Safari...). In a
  terminal session `/interactex main.tex` answers a link instead of opening
  a pane. The link works in any browser, as often as you like, until the
  viewer stops.
- **Unapplied edits are not lost silently.** Closing or reloading a viewer
  window that holds them makes the browser ask first. `/interactex stop` leaves
  such a viewer open and flashes its Apply button (`/interactex stop force`
  closes it anyway). If the viewer stops anyway, for example because the
  Claude session ended, the window keeps your edits and says so in red:
  copy them before closing it.

- The path is relative to the session's folder (or absolute). A
  `% !TEX root = ../main.tex` line at the top of the file you name is
  followed, so you can name a chapter file.
- Running `/interactex` again on the same file reopens the same viewer.
  If the Browser pane is hidden, press Ctrl+Shift+B (Cmd+Shift+B on a Mac).
- **Engine**, by precedence: the engine picker in the viewer's toolbar (for
  this session) > a `% !TEX program = xelatex` magic comment in the main
  file > the plugin setting [`engine`](#settings) > `pdflatex`.
  Before every build the viewer checks which of the three engines are on your
  PATH: missing ones are greyed out in the menu as "(not installed)". If only
  the setting or the default names a missing engine, an installed one is used
  instead (the toolbar says so); if the document's `% !TEX program` line names
  it, the build stops with a message saying which engine to install. With none
  of the three found, the viewer shows how to install MiKTeX or TeX Live.
- Build files (`.aux`, `.log`, `.synctex.gz`, the PDF) go to a temporary
  folder, not next to your main file: your project folder stays as you left
  it. The folder is removed when the viewer closes (or, if it was killed, by
  the next viewer that starts).
- Click-to-edit works for files inside the project folder (the folder of the
  main file). Files pulled in with `\input` from **outside the project folder
  are not watched and cannot be edited** from the viewer.

## Settings

| Setting | Shown as | Values | Default | What it does |
|---|---|---|---|---|
| `engine` | LaTeX engine | `pdflatex`, `xelatex`, `lualatex` | `pdflatex` | The engine used when the main file has no `% !TEX program = ...` line. The toolbar's engine menu overrides it for one viewer. |
| `autoOpen` | Open the viewer | `when I ask`, `when I work on a LaTeX document` | `when I ask` | Whether Claude opens a viewer only when you ask, or by itself as soon as it starts working on a `.tex` document with you. |
| `idleMinutes` | Close an unwatched viewer after (minutes) | a number; `0` = never | `180` | A viewer you opened (`/interactex`) or asked Claude for closes after this long with no window showing it. |
| `autoIdleMinutes` | Close an unwatched automatic viewer after (minutes) | a number; `0` = never | `10` | The same, for a viewer Claude opened on its own. |

**Where to change them:** in a terminal session, `/plugin configure interactex@interactex`.
From a shell, this lists the current values:

```
claude plugin configure interactex@interactex
```

and this sets some (the others keep their values):

```
echo '{"autoOpen": "when I work on a LaTeX document", "autoIdleMinutes": "10"}' | claude plugin configure interactex@interactex --values-stdin
```

Then run `/reload-plugins`, or start a new session.

## Security

- The helper listens on `127.0.0.1` only, on a random port, and checks the
  `Host` header.
- Each run has a random token. The viewer URL carries it and sets an
  HttpOnly, SameSite=Strict cookie; the URL works until the viewer stops, so
  share it only with browsers you use; every request needs that cookie (or the
  token header the plugin uses). Requests from other origins are refused.
- The viewer can read and write only `.tex`, `.bib`, `.sty` and `.cls` files
  inside the project folder, and a save only replaces text that is still
  exactly what the popup loaded.
- LaTeX runs **without** `-shell-escape`. A compile that hangs is killed
  after 120 seconds.

## Building the helper

The Go source is in `helper/` (standard library only). CI builds the four
binaries into `bin/` on pushes to `main`. Locally:

```
cd helper
go test ./...
go test -tags latex ./...   # needs a LaTeX installation
go build -o ../bin/interactex-windows-amd64.exe .
```

## Releasing

1. Bump `version` in `.claude-plugin/plugin.json` whenever the binaries
   change (any change under `helper/`), so installed copies update.
2. Merge to `main` and wait for CI's bot commit
   (`build: binaries for <sha> [skip ci]`) to land on `main`.
3. Only then tag, on that bot commit, so the tag includes the new binaries.

## Third-party licenses

- [PDF.js](https://github.com/mozilla/pdf.js) 6.5.438, Apache-2.0
  (`helper/web/vendor/pdfjs/LICENSE`).
- [KaTeX](https://github.com/KaTeX/KaTeX) 0.19.1, MIT
  (`helper/web/vendor/katex/LICENSE`).

Versions, sources and checksums are in `helper/web/vendor/VENDOR.md`.

## License

MIT, see [LICENSE](LICENSE).
