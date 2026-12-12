# Self-hosted fonts

The woff2 files in `static/` are the latin subsets published by
[Fontsource](https://fontsource.org/), served by the app itself so the browser
makes no third-party requests. All three families are licensed under the SIL
Open Font License 1.1 (`OFL.txt`).

| Family | Fontsource package | Weights | Files in `static/` |
| --- | --- | --- | --- |
| Barlow Semi Condensed (UI text) | `@fontsource/barlow-semi-condensed@5.1.0` | 400, 500, 600, 700 | `barlow-semi-condensed-{400,500,600,700}.woff2` |
| Barlow Condensed (display) | `@fontsource/barlow-condensed@5.1.0` | 600, 700 | `barlow-condensed-{600,700}.woff2` |
| JetBrains Mono (paste box, links, IDs) | `@fontsource/jetbrains-mono@5.1.0` | 400, 500 | `jetbrains-mono-{400,500}.woff2` |

Source URL pattern (each file was checked to start with the `wOF2` signature):

    https://cdn.jsdelivr.net/npm/@fontsource/<family>@5.1.0/files/<family>-latin-<weight>-normal.woff2

Upstream projects:

- Barlow: https://github.com/jpt/barlow (Copyright 2017 The Barlow Project Authors)
- JetBrains Mono: https://github.com/JetBrains/JetBrainsMono (Copyright 2020 The JetBrains Mono Project Authors)
