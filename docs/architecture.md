# SynSP internals

`cmd/synsp` starts the application. `internal/cli` adapts Cobra flags and streams to the application packages. It handles terminal detection, command routing, conventional output, and progress reporting.

| Package | Responsibility |
| --- | --- |
| `internal/datasets` | Reads the published manifest, resolves pinned dependencies, manages the shared cache, and verifies and publishes artifacts. The CLI and dataset browser use the same manager. |
| `internal/synthesis` | Validates requests and the YAML schema, maps dataset pins to PFANT input roles, chooses how to load inputs, calls GoFANT, and writes spectra and run provenance. |
| `internal/experiment` | Generates editable YAML from presets, local PFANT settings, or a blank template. It uses the synthesis schema and dataset resolver and owns atomic configuration writes. |
| `internal/tui/datasetbrowser` and `internal/tui/configwizard` | Own terminal interaction and asynchronous UI state. Each calls a narrow service interface. The wizard returns confirmed YAML to its caller for publication. |
| `internal/inputio` | Provides shared HTTP and context-aware I/O, including redaction of URLs in diagnostics. |

The CLI depends on the application and TUI packages. Synthesis and configuration generation both depend on datasets, and configuration generation uses the synthesis schema. Cobra and Charmbracelet stay at the presentation boundary. Scientific readers, HTTP range handling, and numerical synthesis remain in GoFANT.

Tests in `internal/cli` exercise routing and end-to-end command behavior. Package tests cover cache integrity and concurrency, synthesis provenance, configuration publication, and TUI transitions. Shared synthetic PFANT and manifest fixtures live in `internal/testfixture`.
