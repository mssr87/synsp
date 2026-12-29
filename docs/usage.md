# Using SynSP

## Published datasets and examples

SynSP uses the identifiers, versions, and dependency pins in the [GoFANT dataset manifest](https://data.mssr87.org/gofant/manifest.json). An example such as `examples/arcturus` contains its PFANT run settings and pins the datasets it needs. The same dataset version can be used by several examples or pulled independently.

Run `./synsp datasets` in a terminal to open the dataset browser. Use the arrow keys to browse and `Enter` to focus the scrollable details. Each row is a dataset version. The browser shows the cache size, local availability, and whether the selected setup can read its grid by HTTP ranges.

| Key | Action |
| --- | --- |
| `/` | Search IDs, categories, or versions |
| `c` / `s` | Cycle category or cache-status filters |
| `[` / `]` | Select another visible version of the current dataset |
| `d` / `v` / `x` | Download, verify, or confirm removal of the selected version |
| `r` / `R` | Refresh the remote manifest or retry the last failed operation |
| `Esc` / `q` | Go back or cancel active work, or quit with `q` |

Downloads show the current artifact, transferred bytes, and speed. The browser can use its saved manifest and pinned local resolutions when the server is unavailable. The bare `datasets` command prints the list when stdin or stdout is redirected. Explicit subcommands always use conventional command output.

```sh
./synsp datasets list
./synsp datasets list --json
./synsp datasets info marcs/grid/barbuy-pfant
./synsp datasets pull marcs/grid/barbuy-pfant@v1.0.0
./synsp datasets pull examples/arcturus@v1.0.0
./synsp datasets verify examples/arcturus@v1.0.0
./synsp datasets remove examples/arcturus@v1.0.0
```

`list` and `info` read the published manifest. `list` displays all individual datasets and examples in aligned columns. `info` shows available versions, artifact sizes, cache status, and pinned dependencies. A `cached` status means a file of the expected size is present. Use `verify` to check its SHA-256.

`pull` downloads complete artifacts and their companion indexes and dependencies. It checks sizes and SHA-256 digests before publishing files to the cache. `verify` uses the saved resolution and checks every required artifact offline. `remove` drops a saved dataset or example and reclaims its files that have no other saved references. Shared dependencies stay available to other saved examples and to anyone who pulled them independently. For these commands, omit the version when exactly one candidate is available. Use `@VERSION` when there are multiple candidates. `--version VERSION` is also accepted.

The default cache is the `synsp` directory under the platform’s user cache directory. Pass `--cache-dir ./data-cache` to choose a different location. `blobs/sha256/` holds artifacts by digest so datasets and examples can share files while multiple versions coexist. `resolutions/` holds their pinned identities and dependency references. Concurrent downloads publish complete verified files atomically, and removal waits while another process is using the cache.

### Synthesis with an example

```sh
./synsp synth --preset arcturus --out ./arcturus-hybrid
./synsp synth --preset arcturus --remote-only --out ./arcturus-remote
./synsp datasets pull examples/arcturus@v1.0.0
./synsp synth --preset arcturus --offline --out ./arcturus-offline
```

- **Hybrid (default)** resolves the example automatically and caches catalogs, settings, and the grid’s companion index. It uses a verified full MARCS grid when cached, or reads only the required grid ranges remotely.
- **Offline (`--offline`)** uses the saved resolution and local artifacts. Prepare the complete example with `datasets pull` before going offline.
- **Remote-only (`--remote-only`)** verifies catalogs, settings, and the companion index in memory and uses HTTP ranges for the MARCS grid. It runs without opening or creating a dataset cache.

Preset synthesis defaults to `v1.0.0`. Pass `--version` to select a different published version.

#### Override preset files

File flags replace the corresponding preset inputs. For example, keep the Arcturus datasets and provide your own PFANT run settings.

```sh
./synsp synth --preset arcturus --main ./custom-main.dat --out ./custom-run
```

Supply `--abundances` and `--dissociation` together when replacing composition tables. Use a pair prepared for the same composition. `--molecule-list` replaces the preset molecular catalog and resolves entries relative to the list’s path or URL. A custom `--grid` uses your grid, with an optional explicit `--grid-index` for an HTTP(S) grid. `--offline` requires local overrides and `--remote-only` requires HTTP(S) overrides. Use `--input-dir` as a separate way to select a PFANT setup.

#### Arcturus smoke check

Run this from the repository with a Go-built `./synsp` and `jq`. A fresh cache exercises automatic input downloads and indexed MARCS access. The published `main.dat` requests 6059–6065 Å at 0.02 Å with 0.12 Å Gaussian broadening. The resulting CSV has 281 post-processed samples spanning approximately 6059.2–6064.8 Å.

```sh
smoke=$(mktemp -d)
./synsp --cache-dir "$smoke/cache" synth --preset arcturus --out "$smoke/run"
jq -e '.inputs.preset == {key:"examples/arcturus", version:"v1.0.0"} and
       .settings.start_angstrom == 6059 and .settings.end_angstrom == 6065 and
       .settings.step_angstrom == 0.02 and .spectrum.gaussian_fwhm_angstrom == 0.12 and
       .spectrum.processing == "post_processed" and .spectrum.samples == 281' "$smoke/run/run.json"
test "$(wc -l < "$smoke/run/spectrum.csv")" -eq 282
```

To check offline equivalence, prepare the complete cache, including the approximately 253 MB grid, and compare the spectra.

```sh
./synsp --cache-dir "$smoke/cache" datasets pull examples/arcturus@v1.0.0
./synsp --cache-dir "$smoke/cache" synth --preset arcturus --offline --out "$smoke/offline"
cmp "$smoke/run/spectrum.csv" "$smoke/offline/spectrum.csv"
```

## Synthesis with PFANT files

Point SynSP at a directory containing the standard PFANT inputs.

```sh
./synsp synth --input-dir ./pfant-run --out ./run
```

An explicit file flag takes precedence over the corresponding file in the input directory. Paths passed as flag values are relative to the working directory. You can also use HTTP(S) URLs.

```sh
./synsp synth -i ./pfant-run \
  -g https://example.org/grid.moo \
  -a ./custom-abonds.dat -o ./custom-run
```

`-i` is short for `--input-dir`, `-o` for `--out`, and `-j` for `--workers`.

| Default within `--input-dir` | Override | Short form |
| --- | --- | --- |
| `grid.moo` | `--grid` | `-g` |
| `main.dat` | `--main` | `-m` |
| `absoru2.dat` | `--ionization` | `-I` |
| `hmap.dat` | `--hydrogen-lines` | `-H` |
| `atoms.dat` | `--atomic-lines` | `-A` |
| `partit.dat` | `--atomic-partitions` | `-p` |
| `abonds.dat` | `--abundances` | `-a` |
| `dissoc.dat` (optional) | `--dissociation` | `-d` |
| `mollist.dat` or `molecules.dat` | `--molecule-list` or `--molecules` | `-l` or `-M` |

GoFANT prefers `mollist.dat` when both default molecular files are present. Use `--molecules` to override that selection with a single catalog. Entries in a molecular catalog list are relative to the input directory when supplied, or to the list file’s path or URL otherwise. If the default `dissoc.dat` is absent, GoFANT uses its PFANT dissociation fallback. An explicit file override must be readable.

When you pass every required input explicitly, you can omit `--input-dir`. For example, a run can use files hosted entirely over HTTPS.

```sh
base=https://example.org/pfant
./synsp synth --out ./remote-run \
  --grid "$base/grid.moo" --main "$base/main.dat" \
  --ionization "$base/absoru2.dat" --hydrogen-lines "$base/hmap.dat" \
  --atomic-lines "$base/atoms.dat" --atomic-partitions "$base/partit.dat" \
  --abundances "$base/abonds.dat" --molecules "$base/molecules.dat"
```

HTTP grid servers must support byte-range requests and supply a strong ETag. For other servers, download the grid and use its local path.

Use `--grid-index` with a remote grid and a trusted companion header index. The index can be a local path or an HTTP(S) URL. SynSP checks the index against the grid’s observed size and strong ETag and fails if it cannot use the supplied index. Without the flag, SynSP reads the headers from the grid itself.

```sh
grid=https://data.mssr87.org/gofant/marcs/grid/barbuy-pfant/v1.0.0
./synsp synth -i ./pfant-run -o ./indexed-run \
  --grid "$grid/grid.moo" --grid-index "$grid/grid.moo.index"
```

Each run uses the scientific settings read from the selected `main.dat`. A positive Gaussian full width at half maximum in angstroms enables broadening. The worker limit defaults to one. Ctrl+C cancels the run.

By default, SynSP reports when it starts loading inputs and when synthesis begins. The final line gives the sample count, output directory, and elapsed time.

- `-q` / `--quiet` shows only warnings and errors.
- `-v` / `--verbose` also shows downloads, per-input timings, and synthesis interval counts.

Messages go to stderr in every mode, including when redirected. Successful synthesis leaves stdout empty and writes the results to the output directory.

## Experiment files and scientific flags

### Create an experiment file

Run `./synsp init` in a terminal to choose a starting point, review the dataset pins and scientific settings, and preview YAML before saving. Use `Enter` or `Tab` to advance through fields, `Ctrl+B` to go back a stage, and `Esc` to cancel. The wizard confirms before replacing an existing file.

```sh
./synsp init experiment.yaml --interactive --preset arcturus
./synsp init experiment.yaml --preset arcturus
./synsp init imported.yaml --input-dir ./pfant-run
./synsp init template.yaml
./synsp init - --preset arcturus
./synsp synth experiment.yaml --out ./run
```

Pass a destination path to create an experiment file directly. Use `-` to send only YAML to stdout, or add `--interactive` to open the wizard with the destination filled in. Non-interactive generation requires `--force` to replace an existing file. A generic template marks the required settings for you to fill in. Preset initialization reads the manifest and the small `main.dat` settings file. Grids and catalogs are loaded during synthesis or an explicit `datasets pull`. Imported settings are decoded with GoFANT, and the PFANT directory reference is rebased relative to the saved YAML file.

### Experiment file format

An experiment file contains one YAML document with `version: 1`. This example uses the published Arcturus datasets and supplies the scientific settings directly.

```yaml
version: 1
preset: arcturus
preset_version: v1.0.0
settings:
  temperature_k: 4275
  log_g: 1.55
  atmosphere_metallicity_dex: -0.54
  abundance_offset_dex: -0.54
  hydrogen_metallicity_dex: -0.54
  wavelength_start_angstrom: 6059
  wavelength_end_angstrom: 6065
  wavelength_step_angstrom: 0.02
  interval_width_angstrom: 10
  microturbulence_km_s: [1.65]
  gaussian_fwhm_angstrom: 0.12
```

```sh
./synsp synth arcturus.yaml --out ./native-run
./synsp synth --preset arcturus --wavelength-start 6060 --wavelength-end 6064 --out ./narrow-run
```

The experiment file can select a `preset`, an `input_dir`, or explicit `inputs`. Keys under `inputs` use the file-flag names without `--`, such as `grid`, `grid-index`, `ionization`, and `molecule-list`. Local YAML paths are relative to the experiment file. Local paths passed with flags are relative to the working directory.

`datasets` can pin published files by role with exact `ID@VERSION` values, such as `grid: marcs/grid/barbuy-pfant@v1.0.0`. Use it with a preset or with explicit `inputs` for the remaining files. When replacing composition datasets, select a matching abundance and dissociation pair. Pull any separately pinned datasets before using offline mode.

Set the worker count and dataset access at runtime with `--workers`, `--offline`, or `--remote-only`. The defaults are one worker and hybrid access.

- Omit `settings` to read `main.dat` from the selected preset or inputs. Supply a complete `settings` block to replace `main.dat`. SynSP rejects an explicit `main` file combined with native settings.
- When passing an experiment file, select `preset` or `input_dir` in the file itself. Specific input flags override YAML file selections. A CLI grid replacement also displaces the YAML grid index unless you supply `--grid-index`. Use `--version` to override a YAML `preset_version`.
- Scientific flags apply after loading the base settings. An explicit zero has effect. `--microturbulence` replaces a depth-dependent profile with one uniform velocity. `--gaussian-fwhm 0` disables Gaussian broadening.

### Run multiple experiments

```sh
./synsp synth arcturus.yaml sun.yaml --out ./results
./synsp synth experiments/*.yaml --workers 8 --concurrent-targets 2 --out ./parallel-results
./synsp synth experiment.yaml --targets targets.csv --out ./exploration
```

With several experiment files, SynSP uses each filename stem as its experiment ID. With `--targets`, pass exactly one experiment file and provide an `id` in every CSV row. IDs must be unique even when compared case-insensitively. Use 1–128 ASCII letters, digits, underscores, hyphens, or periods, starting with a letter or digit. Trailing periods, Windows device names, `summary.json`, and names ending in `.synsp-lock` are reserved.

The CSV header can include any scalar key in the scientific settings table below. Use `atmosphere_metallicity_dex` or its CSV alias `metallicity_dex` for atmosphere metallicity. `microturbulence_km_s` takes a single uniform velocity in km/s. `allow_grid_endpoint` takes `true` or `false`. Each nonempty cell overrides the corresponding setting from the experiment file or PFANT base and any scientific flag. Empty cells inherit that setting. Zero and `false` are explicit values.

```csv
id,temperature_k,log_g,metallicity_dex
star-001,4500,2.5,-0.5
star-002,4750,2.5,-0.5
star-003,5000,2.5,-0.5
```

SynSP prepares one group of compatible inputs at a time. Jobs can share an exact grid and its index, ionization data, and line catalogs while using their own composition and scientific settings. Dataset access follows the usual hybrid, offline, or remote-only strategy. For shared HTTP grids, a bounded in-memory opacity cache reuses byte ranges. `--workers` sets the total GoFANT worker budget and `--concurrent-targets` caps the number of experiments in flight. Both default to one.

Multi-experiment runs write one `spectrum.csv` and `run.json` bundle per ID in a new output directory. This layout also applies to a CSV containing one row. Each run records effective settings and input provenance. CSV-derived runs record the CSV checksum and row number. For those runs and runs with multiple experiment files, `run.json` uses `workers: 0` to indicate SDK assignment from the global budget in `summary.json`.

`summary.json` lists experiments in input order even when execution groups compatible inputs together. It includes relative output paths, durations in milliseconds, experiment file identity, and any errors. Durations include time spent waiting for ordered delivery within a wave of concurrent experiments. The statuses are `succeeded`, `failed`, `cancelled` for interrupted or discarded work from a submitted wave, and `unexecuted` for work that never reached synthesis. SynSP stops at the first execution error, keeps complete bundles, and publishes the summary on normal completion, failure, or Ctrl+C. Progress goes to stderr.

### Scientific settings reference

| YAML `settings` key | CLI flag | Meaning |
| --- | --- | --- |
| `temperature_k` | `--temperature` | Effective temperature in kelvin |
| `log_g` | `--log-g` | Base-10 log of surface gravity in cgs |
| `atmosphere_metallicity_dex` | `--metallicity` | [Fe/H] for atmosphere grid selection, in dex |
| `abundance_offset_dex` | `--abundance-offset` | Offset applied to the composition tables, in dex |
| `hydrogen_metallicity_dex` | `--hydrogen-metallicity` | Metallicity for hydrogen profiles, in dex. Native settings default to the model’s metallicity when omitted. |
| `wavelength_start_angstrom`, `wavelength_end_angstrom`, `wavelength_step_angstrom` | `--wavelength-start`, `--wavelength-end`, `--wavelength-step` | Wavelength bounds and spacing in angstroms |
| `interval_width_angstrom` | `--interval-width` | Synthesis block width in angstroms, a positive multiple of the step |
| `microturbulence_km_s` | `--microturbulence` | One uniform velocity or a YAML sequence of velocities in km/s |
| `microturbulence_log_tau` | | Optional optical depths for the YAML velocities, one per velocity |
| `gaussian_fwhm_angstrom` | `--gaussian-fwhm` | Optional Gaussian full width at half maximum in angstroms |
| `output_step_angstrom` | `--output-step` | Optional resampling step in angstroms. Zero keeps the synthesis step. |
| `disk_position_mu` | `--disk-position-mu` | Optional direction cosine in [0, 1] for specific intensity. Native settings default to disk-integrated flux. |
| `allow_grid_endpoint` | `--allow-grid-endpoint` | Optional opt-in to endpoint selection for out-of-grid targets |

Native settings require the temperature, gravity, atmosphere metallicity, abundance offset, wavelength bounds and step, interval width, and microturbulence. When overriding a preset or PFANT run with `--metallicity`, the inherited abundance offset and hydrogen metallicity remain in effect. SynSP rejects nonfinite settings, invalid intervals, and native or scientifically overridden spans above 1,000,000 samples including the final guard sample.

## Outputs

Choose a new output directory under an existing parent. SynSP publishes the bundle after synthesis and writing both files succeed. An existing output path is an error.

- `spectrum.csv` contains wavelength in angstroms, the emergent spectrum, the continuum, and dimensionless normalized flux. The absolute columns use unscaled cgs values per hertz. The CSV contains the broadened spectrum when enabled, or the raw spectrum otherwise.
- `run.json` records the effective settings, sampling and units, flux geometry, selected MARCS models, software versions, warnings, and input provenance. For an example run it includes the dataset strategy, preset version, and exact dataset versions. `inputs.config` records the experiment file path and digest. `inputs.files` identifies files used during synthesis. `inputs.preset_overrides` records the original dataset identity and expected digest for each replaced preset file. A replacement is identified by `replacement_file` or, when the YAML settings replace the preset’s `main.dat`, `replacement_config`.

In schema version 1, `sha256` records the computed digest of a fully read file. When a manifest supplies a digest, `expected_sha256` gives that reference and `checksum_status` is `verified` after a match. A range-read grid records its URL, observed size, and strong ETag under `grid.moo`. For a manifest-pinned grid read by ranges, `checksum_status` is `not_checked` and `sha256` is omitted. If an index was used, `inputs.files["grid.moo.index"]` records its identity and digest. URL provenance omits user information, query strings, and fragments.

The tests exercise synthesis with small, synthetic PFANT inputs and in-process HTTP responses.

SynSP is distributed under the GNU GPL. Consult GoFANT’s [dataset provenance and upstream attribution](https://github.com/mssr87/gofant/blob/v0.1.0/docs/datasets.md) for the individual datasets.

For package ownership and dependency boundaries, see [SynSP internals](architecture.md).
