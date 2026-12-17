---
name: using-interactex
description: How to work with InteracTeX, the live LaTeX PDF viewer: when to open, list or close viewers with the mcp__interactex__open / list / stop tools, which file to pass, how it behaves in the desktop app versus a terminal, how to edit .tex files while the person watches, and its settings (engine, automatic opening, idle times). Use whenever the person wants to see, preview, render, compile or interactively edit a LaTeX (.tex) document, asks why their LaTeX does not build or pastes a LaTeX error, asks about the viewer or its settings, or reports something they see in it, even if they never name InteracTeX.
---

# Working with InteracTeX

InteracTeX shows a LaTeX document as a live PDF beside the chat. It recompiles on
every save of the document's files (yours, the person's or another editor's),
highlights what changed, and lets the person double-click the PDF to edit the
source in a popup, or switch to a full TeX view. You edit the `.tex` files with
your normal tools; the viewer picks the changes up by itself and marks your edits
in their own colour.

## Opening and closing

- **Open:** call `mcp__interactex__open` with `file` = the document's **main**
  `.tex` file, the one with `\documentclass` (absolute, or relative to the working
  directory). If the person points at a chapter file, find the main file that
  `\input`s or `\include`s it and pass that; a chapter with a `% !TEX root = ...`
  line also works on its own.
- **When:** the tool's description says whether to open it only when the person
  asks, or as soon as you start working on a LaTeX document with them. That
  follows a setting the person chose, so go by the description.
- **reason:** `"asked"` (the default) when the person asked for the viewer;
  `"auto"` when you open it on your own. With no window showing it, an
  auto-opened viewer closes by itself after `autoIdleMinutes` (default 10),
  and one the person asked for (or opened with `/interactex`) after
  `idleMinutes` (default 180); `list` shows the actual times.
  An unwatched auto-opened viewer is reused for the next auto-opened
  document instead of starting another.
- **What is running:** `mcp__interactex__list` shows each viewer's file, who
  opened it and so how it ends, how long it has run, how many windows show it
  and whether any of them hold unapplied edits. A viewer that closed itself
  for idleness shows up once, marked closed, in the next list; tell the
  person if it matters, and open it again if they still need it.
- **Already open:** calling `open` again for the same document just shows it
  again (no second viewer). Different documents each get their own viewer.
- **Close:** call `mcp__interactex__stop` with the main file to close that
  viewer, or with no file to close all of them. A viewer whose window holds
  edits the person has not applied stays open and its Apply button flashes:
  tell the person, and pass `force: true` only if they say to drop the edits.
  All viewers close by themselves when the session ends.
- The person can do the same with `/interactex <file.tex>` and `/interactex stop`
  (which also leaves a viewer with unapplied edits open; `/interactex stop force`
  closes it anyway).
- When a viewer stops (closed, idle, or the session ends) while a window holds
  unapplied edits, that window keeps them and says so; the browser also asks
  before such a window is closed.

## Settings

The person sets these in the plugin's settings; you cannot change them with
the tools. When they ask to change one, tell them the name and where it lives.

| Setting | Values (default first) | Effect |
|---|---|---|
| `engine` | `pdflatex`, `xelatex`, `lualatex` | Default engine. A `% !TEX program = xelatex` line at the top of the main file overrides it, and the toolbar's engine menu overrides both for one viewer. Suggest the magic comment when a document needs a particular engine (fontspec, unicode-math: xelatex or lualatex). The viewer greys out engines that are not installed, uses an installed one when only the setting names a missing engine, and refuses to build when the document's `% !TEX program` line names one: then the person must install it (MiKTeX Console, or `tlmgr` in TeX Live) or change the line. |
| `autoOpen` | `when I ask`, `when I work on a LaTeX document` | Whether you open viewers on your own. The `open` tool's description says which is on. |
| `idleMinutes` | `180` (0 = never) | Minutes a viewer the person opened or asked for stays with no window showing it. |
| `autoIdleMinutes` | `10` (0 = never) | The same for viewers you opened on your own. |

Where: `/plugin configure interactex@interactex` in a terminal session, or
from a shell `claude plugin configure interactex@interactex` (it lists the
current values; `--values-stdin` takes a JSON object of new ones). Then
`/reload-plugins` or a new session.

## Where it shows

- **Claude desktop app:** in the built-in Browser pane. If the pane is hidden,
  tell the person Ctrl+Shift+B (Cmd+Shift+B on a Mac) shows it.
- **No Browser pane (Claude Code in a terminal, an IDE):** `open` answers a link
  instead. Give the person that link exactly as returned; it works in any
  browser, as often as needed, until the viewer stops.
- **`where: "browser"`:** opens the viewer in the system's default browser
  (Chrome, Edge, Safari...). Use it only when the person asks for their own
  browser. In the viewer itself, the arrow button at the far right of the
  toolbar does the same.

## Editing while the viewer is open

- Save edits with your normal file tools. There is no need to run `pdflatex`,
  `xelatex` or `latexmk` yourself while a viewer is open: it compiles on every
  save, into its own temporary folder (nothing is written next to the `.tex`
  files).
- The person may have the same paragraph open in the viewer's popup or TeX view.
  The viewer merges your edit into theirs, or shows both versions side by side
  when you both changed the same lines, and lets them choose. Keep edits focused
  and avoid rewriting whole files when a small edit does.
- When the build fails, the viewer keeps showing the last successful version and
  lists the errors (file and line). If the person reports an error, read that
  line; common causes are an undefined command whose package is not loaded (for
  example `\operatorname` and `\text` need `amsmath`) or an unclosed brace or
  environment.
- If MiKTeX is set to ask before installing a missing package, a build can
  hang until it times out: tell the person to allow automatic package
  installs in the MiKTeX Console, or install the package there.
- The viewer's file menu lists only the files the document uses (`\input`,
  `\include`, `\subfile`, `\import` at any depth, and its `.bib`), so a new file
  shows up once the main file pulls it in.

## What the person can do in the viewer

So you can answer questions about it:

- **Toolbar, left to right:** folder button (open another main `.tex` file from
  the system dialog; greyed while any window of that viewer holds unapplied
  edits, since switching reloads them all), the file name with "(+N more)" for
  its included files, a globe (green: connected), the build state (spinner,
  green check, red X: click it for the errors); on the right, "‹ N changes ›"
  after switching from the TeX view back to the PDF, the PDF / TeX switch,
  zoom, the LaTeX engine, Save PDF, and "open in your browser".
- **Save PDF** (the download button, or Ctrl+S / Cmd+S): asks where to save,
  starting in the document's folder with the main file's name (`thesis.tex`
  gives `thesis.pdf`). Builds themselves go to a temporary folder, so this is
  how the person gets a PDF to keep.
- **Double-click the PDF:** opens a small editor on that paragraph, with a
  preview; **Apply** (or Ctrl+Enter) writes it to the file.
- **PDF / TeX switch:** a full editor of the source, with the same Apply.
- The LaTeX engine can be picked in the toolbar; see Settings for the default.
