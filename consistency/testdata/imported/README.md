# Imported test files

Files no current writer makes, taken from
[golaz](https://github.com/mfbonfigli/golaz) v0.2.2
(`internal/laz/testdata`, Apache-2.0, Copyright (c) 2026 Massimo Federico
Bonfigli). golaz's `scripts/fixturegen` generated the less ordinary ones with
LASzip's own C++ classes, which its DLL does not expose:

| File | Why it is here |
|---|---|
| `las10_10pts.*`, `las11_10pts.*` | LAS 1.0 and 1.1 with point format 4, as LASzip reads them |
| `las12_pf3_1000pts_with_extrabytes_v1.laz` | Chunked, with items of version 1 |
| `las12_pf3_1000pts_with_extrabytes_v1pw.laz` | The unchunked compressor (1), with items of version 1: no pointer, no chunk table |
| `las14_pf7_v3_multichannel_1000pts.*` | Scanner channels switching in blocks of a few points, version 3 |
| `las14_pf8_v4_multichannel_1000pts.*` | The same, version 4, which LASzip reads and lazrs refuses |

`corpus.py` copies them into the corpus, and the references' answers about them
are recorded in `answers.json` like the others'.
