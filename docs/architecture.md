# SynSP internals

`cmd/synsp` starts the application. `internal/cli` adapts Cobra flags and streams to the application packages. It handles terminal detection, command routing, conventional output, and progress reporting.

| Package | Responsibility |
| --- | --- |
| `internal/datasets` | Reads the published manifest, resolves pinned dependencies, manages the shared cache, and verifies and publishes artifacts. The CLI and dataset browser use the same manager. |
| `internal/synthesis` | Validates requests and the YAML schema, maps dataset pins to PFANT input roles, chooses how to load inputs, calls GoFANT, and writes spectra and run provenance. |
| `internal/experiment` | Creates editable YAML experiment files from presets, local PFANT settings, or a blank template. It uses the synthesis schema and dataset resolver and publishes the files atomically. |
| `internal/tui/datasetbrowser` and `internal/tui/configwizard` | Own terminal interaction and asynchronous UI state. Each calls a narrow service interface. The wizard returns confirmed YAML to its caller for publication. |
| `internal/inputio` | Provides shared HTTP and context-aware I/O, including redaction of URLs in diagnostics. |

The CLI depends on the application and TUI packages. Synthesis and experiment file generation both depend on datasets and use the same YAML schema. Cobra and Charmbracelet stay at the presentation boundary. Scientific readers, HTTP range handling, and numerical synthesis remain in GoFANT.

Synthesis resolves experiment settings and pinned inputs before grouping jobs. Each group has one grid and one set of prepared catalogs. Composition is resolved per target, with reuse for matching files. SynSP passes bounded waves of options to GoFANT and writes each result in its callback. The same preparation and bundle writer serve single runs.

Tests in `internal/cli` exercise routing and end-to-end command behavior. Package tests cover cache integrity and concurrency, synthesis provenance, experiment file publication, and TUI transitions. Shared synthetic PFANT and manifest fixtures live in `internal/testfixture`.

## Multi-experiment benchmark

Six equivalent experiments used the synthetic PFANT inputs from `internal/testfixture` and a single-record MARCS grid. The HTTP runs served those same files over loopback with a strong ETag and a companion index. Each measurement includes CLI startup and bundle publication. Windows were 5000–5002 Å and 4900–5200 Å at a 0.05 Å step. Independent runs used six sequential CLI processes with one worker each. Shared serial used one process and one worker. Shared parallel used one process, four workers, and up to three simultaneous targets.

| Window | Access | Execution | Median seconds | Experiments/s | Peak RSS MiB | Full GETs | Range GETs |
| --- | --- | --- | ---: | ---: | ---: | ---: | ---: |
| Short | Local | Independent | 0.061 | 98.6 | 17.6 | 0 | 0 |
| Short | Local | Shared serial | 0.016 | 376.6 | 20.2 | 0 | 0 |
| Short | Local | Shared parallel | 0.014 | 422.3 | 24.5 | 0 | 0 |
| Short | HTTP | Independent | 0.102 | 58.7 | 18.6 | 54 | 12 |
| Short | HTTP | Shared serial | 0.023 | 263.0 | 22.1 | 9 | 2 |
| Short | HTTP | Shared parallel | 0.021 | 287.0 | 26.0 | 9 | 2 |
| Wide | Local | Independent | 0.305 | 19.7 | 19.6 | 0 | 0 |
| Wide | Local | Shared serial | 0.266 | 22.5 | 22.1 | 0 | 0 |
| Wide | Local | Shared parallel | 0.112 | 53.6 | 26.9 | 0 | 0 |
| Wide | HTTP | Independent | 0.358 | 16.7 | 20.5 | 54 | 12 |
| Wide | HTTP | Shared serial | 0.281 | 21.3 | 23.4 | 9 | 2 |
| Wide | HTTP | Shared parallel | 0.113 | 53.1 | 27.5 | 9 | 2 |

Three trials ran on arm64 macOS. RSS is the largest per-process maximum reported by `/usr/bin/time -l`. All spectra for a given window matched byte for byte. HTTP runs fetched the grid only by range. In a separate local wide-window run with four workers and three simultaneous targets, six experiments took 0.108 s and peaked at 28.4 MiB RSS. Sixty experiments took 0.977 s and peaked at 27.9 MiB RSS. These measurements characterize the synthetic fixture and loopback server. Hosted grids and larger catalogs can have different costs.
