# go-djvu

[![Go Reference](https://pkg.go.dev/badge/github.com/obulat/go-djvu.svg)](https://pkg.go.dev/github.com/obulat/go-djvu)
[![CI](https://github.com/obulat/go-djvu/actions/workflows/ci.yml/badge.svg)](https://github.com/obulat/go-djvu/actions/workflows/ci.yml)

A DjVu decoder and writer in pure Go: no cgo, no DjVuLibre, no dependencies outside the standard library. It reads bundled, indirect and single-page DjVu documents, renders their pages (bitonal masks, wavelet layers, palettes and all) pixel for pixel as DjVuLibre does, reads their hidden text with word boxes, outlines, links and metadata, and writes documents back with a new table of contents or metadata.

It was written clean-room from the [DjVu v3 specification](https://www.cuminas.jp/docs/techinfo/DjVu3Spec.pdf) (LizardTech, November 2005), without reading DjVuLibre's source. DjVuLibre's command-line tools (`bzz`, `djvused`, `djvudump`, `djvmcvt`, `djvuextract`, `ddjvu`, `cjb2`, `c44`) served only as a black box to compare output against. It is the engine of [DjVu Viewer](https://github.com/obulat/djvu-viewer), a desktop reader.

## Install

```bash
go get github.com/obulat/go-djvu
```

Go 1.25 or later.

## Use

```go
import djvu "github.com/obulat/go-djvu"

doc, err := djvu.Open("book.djvu")
if err != nil {
	log.Fatal(err)
}
defer doc.Close()

// Page 1 as an image 800 pixels wide, its height in proportion.
info, _ := doc.PageInfo(0)
img, err := doc.Render(0, 800, 800*info.Height/info.Width)

// Its words, with their boxes in the page's pixels.
words, _ := doc.Words(0)

// The table of contents, the links and the metadata.
outline, _ := doc.Outline()
ann, _ := doc.Annotations(0)
meta, _ := doc.Metadata()

// Write the book back with a new title.
if meta == nil {
	meta = map[string]string{}
}
meta["title"] = "A better title"
err = doc.WriteFile("book.djvu", djvu.Changes{Metadata: &meta})
```

`Image(i)` renders a page at full size; `Render(i, w, h)` at any size, straight at screen size when smaller than the page. `Text(i)` returns a page's text zones as the file has them. The package also decodes the formats inside DjVu on their own: `DecodeBZZ` and `EncodeBZZ`, `DecodeJB2`, `IW44`, `DecodePalette`, `DecodeText`, `DecodeOutline`, `ParseExprs`. See the [package documentation](https://pkg.go.dev/github.com/obulat/go-djvu).

## Untrusted files

Books come from anywhere, so the decoder treats every file as hostile:
- Sizes the data claims are bounded: images and symbols at 2²⁶ pixels, renders at 2²⁸ (a gigabyte of RGBA), BZZ blocks at their format's limit; an indirect document's components are read from its own folder alone.
- A panic in a decoder, as corrupt data could cause past the checks, comes back from the exported function as an error rather than crashing the program.
- `go test -fuzz` targets cover document parsing, BZZ, JB2 and IW44; a recovered panic counts as a failure there, so fuzzing still finds the bug behind it. Millions of inputs have found none.

## How it was made

go-djvu was written by Claude (Anthropic's Claude Code, with Claude Opus 5.5) in conversation with [Olga Bulat](https://github.com/obulat), who set the goals and the clean-room rules and tried it on her library. Every rule the spec leaves open or gets wrong was settled by measurement: building pages with the tests' own encoders, rendering them with DjVuLibre's `ddjvu`, and comparing pixel for pixel. The spec errata and rendering rules below record what that found. The tests keep comparing with DjVuLibre on every run.

## Status

| Part | Spec | State |
|---|---|---|
| IFF85 container, `AT&T` magic, even padding | 8.1–8.2 | Done |
| Bundled and indirect multipage documents (`DIRM`), single pages | 8.3.1–8.3.2 | Done |
| `INFO`: size, resolution, gamma, rotation | 8.3.11 | Done |
| `INCL` shared components (`FORM:DJVI`) | 8.3.12 | Done |
| Z´-coder, contexts and pass-through | Appendix 3 | Done |
| BZZ | Appendix 4 | Done |
| JB2 bitonal masks (`Sjbz`, shared `Djbz` dictionaries) | Appendix 2 | Done |
| IW44 wavelet layers (`BG44`, `FG44`, `TH44`) | Appendix 1 | Done |
| Foreground palette (`FGbz`) | 8.3.10 | Done |
| Compositing mask, foreground and background; gamma; rotation | 7.1.3, 8.3.11 | Done |
| JPEG layers (`BGjp`, `FGjp`) | 8.3.13 | To do, with Go's `image/jpeg`; pages with them return an error |
| G4 masks (`Smmr`) | | To do, with `golang.org/x/image/ccitt`; pages with them return an error |
| Hidden text (`TXTz`, `TXTa`) | 8.3.5 | Done |
| Outline (`NAVM`), annotations (`ANTz`, `ANTa`): links, metadata | 8.3.3–8.3.4 | Done |
| Writing: BZZ compression, bundled documents with a new outline and metadata | 8.3.2–8.3.4, Appendix 4 | Done; documents of separate files to do |

## Speed

`Document.Image(i)` renders a page at full size, as DjVuLibre does. `Document.Render(i, w, h)` scales it to any size, averaging the pixels each output pixel covers. How fast it renders:
- **Layers in parallel.** The layers decode at the same time, and colour planes and rows spread over all cores.
- **No needless scans.** Coefficient decoding keeps a count of each bucket's active coefficients, so a band with nothing yet to refine costs one decision instead of a scan of all its coefficients.
- **Screen size directly.** Smaller than the page, `Render` never makes the page at full size. The background and foreground layers are averaged straight from their own samples, weighting each by the integral of the linear interpolation over the output pixel, as enlarging would. The mask becomes the share of each output pixel it covers, and the ink's colour is averaged under it. On every sampled page of the test library this is within 2 levels on average of the full page shrunk.

The result: a 3400×4700 colour scan renders at screen size in about 70 ms, against DjVuLibre's 90, and an ordinary page in about 4 ms. None of the 27 books in the test library uses JPEG or G4 layers.

## Spec errata

The spec has mistakes that DjVuLibre's output settles:

- **Z´-coder, Figure 1.**
  - The more probable symbol is decoded when C ≥ Z, not C > Z.
  - An MPS moves the context's state only when A ≥ θ **and** the new interval needs renormalizing (Z ≥ 0x8000). The figure says A ≥ θ alone, and the text says states with θ = 0 always move. Followed literally, decoding goes wrong after a handful of symbols.
- **Z´-coder, Figure 2.** Pass-through decoding splits the interval at 0x8000 + A/2, not 0x8000 + 3A/8. The two agree only while A = 0, so the spec's formula decodes a BZZ stream's first block and fails on the next.
- **Z´-coder, Table 9.** Nine cells are misprinted in the spec itself ("0x0SAD", "1?0", "0x0D½8", …). Eight are restored from their twin rows: states 85–145 and 146–250 repeat with next states 43 apart. State 163's "0x011?" is 0x0117, not its twin's 0x011A: JB2 pages go wrong after a few hundred symbols with the twin's value. The list is in `zp.go`.
- **BZZ, 13.2.1.2.**
  - The context line is garbled: contexts 0 and 1 follow an index of 0 or 1, and context 2 follows anything else.
  - `freq[j]` is a typo for `freq[k]`, and the move-to-front rotation applies to every index, not only those above 3.
  - On overflow the frequencies shift right by 24, as the pseudo-code says. The prose says 28 (divide by 0x10000000), which fails.

- **IW44, the Z´-coder's pass-through bits** (signs, and refinement bits after the second): split at the spec's 0x8000 + 3A/8. BZZ splits at 0x8000 + A/2. The two encoders differ.
- **IW44, 10.5.3.1.** The context for decoding a bucket counts its parent coefficients that are *not* zero; the spec says the ones that are.
- **IW44, 10.5.4.** The activation contexts follow the bucket's ACTIVE flag, not the block band's. A newly active coefficient is set to 11/8 of its step, not 3/2.
- **IW44, 10.5.5.** A refinement sets the coefficient to the middle of the half of its interval the bit picks: [L, L+2s) with L a multiple of 2s becomes L + s/2 or L + 3s/2. The spec's ±s/2 agrees only for values already at a middle.
- **IW44, 10.6.4.** The first prediction case is printed c − ⌊(9(…) − (…) + 16)/32⌋. It is c + ⌊(9(…) − (…) + 8)/16⌋, as its weights must sum to 1.
- **IW44, 10.6.4, rows of 4 to 7 samples.** DjVuLibre's lifting reads the odd samples just past a row's end, up to index 7, as copies of the row's last odd sample, not as zero. Rows of up to 3 or of 8 and more samples, and all columns, follow the spec. At the coarsest scale this concerns layers 49 to 112 pixels wide, and similar ranges at the finer scales, so small foregrounds and thumbnails. The rule came from impulse responses: `iw44_probe_test.go` encodes IW44 data with a single chosen coefficient, with a small Z´-coder encoder, and compares DjVuLibre's rendering of it.
- **IW44, 10.6.4, overflow.** DjVuLibre keeps the samples of the inverse transform in 16 bits. Where sharp black-and-white detail makes a lifting pass overflow, the result wraps around rather than clamps, and those pixels come out inverted. It happens on a few pages of real books. The wrap is certain after the column passes. After the row passes no test image overflows, so wrapping there too is the natural guess but unconfirmed.
- **IW44, 10.6.7.** Blue is Y + 2Cb − ⌊Cb/4⌋, not Y + ⌊7Cb/4⌋.
- **Directory, 8.3.2.** The file of annotations every page includes, which holds the document's metadata, has type 3. The spec lists types 0 to 2 only.
- **Metadata.** The spec names no metadata. DjVuLibre's `djvused` keeps it as `(metadata (key "value") …)` in that shared annotation file, and go-djvu reads and writes it the same way.
- **Text, 8.3.5.**
  - A zone's text offset is biased by 0x8000, like its coordinates. The spec says the field is unused and 0.
  - Each zone's text ends with the separators after it, and some words hold separators at the start or in the middle too. `Text` drops the trailing ones; `Words` drops them all.
  - Regions are placed like columns and words, from the previous zone's lower right corner. The spec names neither rule for them.
  - A page's own zone is placed absolutely, in DjVu's coordinates from the bottom left.
- **JB2, 11.2.5.2.** In phase 2 of decoding a number, a 0 means the value is in the range tested, not a 1.
- **JB2, 11.5.8.** The first text line is placed from column 0, not column 1. Rows count from the bottom as the spec says.

Settled the same way, and as the spec says: the two pixel templates (moving any one pixel breaks decoding); aligning a refined symbol with its match on the left of two central columns and the lower of two central rows; trimming blank edges from library symbols; descending the integer tree through decisions the range settles.

## Writing

`Document.WriteFile(path, Changes{Outline, Metadata})` writes a bundled document with a new table of contents or metadata. The directory is rebuilt, and every other chunk is copied byte for byte. The file is written to a temporary file, parsed again, and only then renamed over the old one.

BZZ compression needs a Z´-coder encoder, which the spec doesn't describe. The decoder pins it down. The code values the decoder can still read always form an interval [L, L + 0x10000 − A):
- a more probable symbol raises L by Z − A;
- a less probable one keeps L;
- renormalizing doubles L and the width.

So the encoder is an ordinary arithmetic coder over L, with carries, which ends on the interval's last value and drops the 0xFF bytes the decoder reads past the end anyway. The BZZ encoder sorts the block's suffixes and codes the move-to-front indices with the decoder's contexts. DjVuLibre's `bzz -d` decompresses all of it, `djvused` reads the outlines and metadata written, and `ddjvu` renders the pages as before.

As `djvused` does, a single page that gets an outline or metadata becomes a document of one page, since only a document has a directory and a shared annotation file.

## Rendering

The spec says little about how a page's layers combine. DjVuLibre does it this way, measured with pages built by the tests:

- **`FGbz` layout.** After the colours comes the number of blits as a plain 24-bit integer. Only the 16-bit colour indices after it are BZZ-coded. The count matches the mask's blits on every palette page of the test library.
- **Subsampling.** A layer's factor is the smallest f in 1–12 with ⌈page size / f⌉ equal to the layer's size.
- **Background.** Enlarged by linear interpolation in sixteenths of a pixel, down the columns first and rounded to bytes, then along the rows. Output sample x reads the layer at round(16x/f) − round(8 − 8/f) sixteenths, clamped at the edges. Rows are counted from the bottom, so a layer that overhangs the page loses its top rows.
- **Foreground layer (`FG44`).** Not interpolated: each sample covers an f×f block, counted from the bottom left. It shows only through the mask.
- **Palette colours.** Each shape is painted in its colour. Where shapes overlap, their colours add, saturating at 255: a pixel is not just the later shape's colour. Shapes fall into groups, and a group's colour counts once per pixel. The rule, which fits 800 random pages of two and three colours:
  - each colour has an open group, which a shape of that colour joins;
  - a colour's group closes when a shape of it stands left of the group's last shape;
  - when a shape stands left of the shape before it, that shape's group closes, along with every group opened no later than it.
- **No background.** A page without one is bitonal: the mask is black on white, and any palette or foreground layer is ignored.
- **Gamma.** Each layer is corrected to the display's 2.2 before the layers combine, as 255·(v/255)^(γ/2.2). Overlapping palette colours therefore add up corrected. Gammas outside [0.3, 5] count as the nearer bound.
- **Rotation.** Flag 5 turns the page 90° clockwise and flag 6 counter-clockwise, as the spec's table says.

The rule came in two steps. A simpler one, that a step left ends every group, fitted 398 of 400 random pages. The two misses showed that a group opened after the step's previous shape survives the step. The tests' JB2 encoder built the pages, ddjvu rendered them, and colours of 10 and 37 (then 1, 6 and 36) made each pixel's sum tell which groups counted.

## Test

The tests compare with DjVuLibre's tools, so those must be installed (`brew install djvulibre`). The tests skip themselves without them or without books:

```bash
DJVU_CORPUS=~/Books DJVU_TEST_FILE=~/Books/some/book.djvu go test ./...
```

Masks are compared pixel for pixel with `ddjvu -mode=mask`: every page of `DJVU_TEST_FILE`, and three pages of each book in `DJVU_CORPUS`. Pages re-encoded with `cjb2` must decode exactly too.

Wavelet layers are extracted with `djvuextract` and compared with `ddjvu`'s rendering of them. Other tests:
- `c44` encodes a page in grey, in colour, as several chunks and with a chroma delay.
- `c44` encodes images of every width from 8 to 130 pixels.
- Single coefficients, coded with the test's own encoder, are compared one at a time.
- Black-and-white noise, which overflows the transform's 16 bits.

Whole pages are compared with `ddjvu` at full size: every page of `DJVU_TEST_FILE`, three pages of each book. Pages the tests build themselves cover the rest:
- Backgrounds at every subsampling factor, on pages that are exact multiples and on pages they overhang.
- Foreground layers at every factor.
- 100 random pages of overlapping palette shapes. A small JB2 encoder (`jb2_encoder_test.go`) places the shapes where real encoders wouldn't.
- Pages without a background, the four rotations, and gammas from 0.1 to 25.5.

Text layers are compared zone by zone with `djvused`'s `print-txt`, on every page of every book that has one. Outlines are compared with `print-outline`, annotations with `print-ant`, and metadata with `print-meta`.

Without `DJVU_CORPUS` and `DJVU_TEST_FILE`, the tests that need books skip themselves; those that build their own pages still run. CI runs them all with DjVuLibre installed, and fuzzes each decoder for a while.

## License

[MIT](LICENSE).
