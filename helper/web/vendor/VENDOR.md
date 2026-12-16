# Vendored third-party files

Downloaded from the official npm registry, integrity checked against the
registry's `dist.integrity` (sha512), extracted in an empty directory; only
the files below were copied. Nothing from the packages was executed during
vendoring.

## PDF.js (`pdfjs/`)

- Package: `pdfjs-dist` 6.5.438 (Mozilla, https://github.com/mozilla/pdf.js)
- Source: https://registry.npmjs.org/pdfjs-dist/-/pdfjs-dist-6.5.438.tgz
- Tarball sha256: `7461aefcd27c4ef0dd76f9ca5760f09466eb6b3f934432670c12132e7b3d6faa`
- License: Apache-2.0 (`pdfjs/LICENSE`)
- Files (from `legacy/build/`), sha256:
  - `pdf.min.mjs` `522ad2c83bc8a0010e7f0cc60d0892b77c8d2bf2c9702dc12288311d94270f42`
  - `pdf.worker.min.mjs` `b4c8353ded0d88d2e2009574a29eb4e0c3ff7e942ecdf51ef5f71566a9667f31`
  - `LICENSE` `0d542e0c8804e39aa7f37eb00da5a762149dc682d7829451287e11b938e94594`
  - `text_layer.css`: the `.textLayer` rules (lines 648-796) of `legacy/web/pdf_viewer.css` (file sha256 `d341eac2069f7f3c1f68d1edc297b665fd8a0e2a593e145b85200729823df2a2`), copied verbatim with a header comment.
- Not vendored (size): `cmaps/`, `standard_fonts/`, `wasm/`. LaTeX output
  embeds its fonts, so these are rarely needed; JPEG 2000 / JBIG2 images
  and PDFs relying on non-embedded standard fonts may render imperfectly.

## KaTeX (`katex/`)

- Package: `katex` 0.19.1 (https://github.com/KaTeX/KaTeX)
- Source: https://registry.npmjs.org/katex/-/katex-0.19.1.tgz
- Tarball sha256: `24da5a599eb2fcede2e270b99a6ff48bca816beecc95feeb84e8cccbd1bb34fd`
- License: MIT (`katex/LICENSE`)
- Files (from `dist/`), sha256:
  - `katex.min.js` `fa140498b8cfc8302cbe5e7cb1bdbc1f952bc38b3fa258ede09e73edbf9a74bc`
  - `katex.min.css` `00e0b094171b07f58422075f469b4feac2b2f7bce1aeec943c08da4d697f4dcf`
  - `auto-render.min.js` (from `dist/contrib/`) `e5372d199bcdae8b4de71d0f7ceba72a4ba12774a27c60a6f1f77d03b3228ee4`
  - `fonts/*.woff2` (all 20; the `.woff` and `.ttf` fallbacks are omitted)
