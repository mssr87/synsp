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

## Outputs

Choose a new output directory under an existing parent. SynSP publishes the bundle after synthesis and writing both files succeed. An existing output path is an error.

- `spectrum.csv` contains wavelength in angstroms, the emergent spectrum, the continuum, and dimensionless normalized flux. The absolute columns use unscaled cgs values per hertz. The CSV contains the broadened spectrum when enabled, or the raw spectrum otherwise.
- `run.json` records the run settings, sampling and units, flux geometry, selected MARCS models, software versions, warnings, and input provenance. For an example run it includes the dataset strategy, preset version, and exact dataset versions. `inputs.files` identifies the files used. `inputs.preset_overrides`, when present, maps each replaced preset input to its original dataset identity, expected digest, and replacement entry in `inputs.files`. A displaced grid index has no replacement entry when the custom grid is opened without an index.

In schema version 1, `sha256` records the computed digest of a fully read file. When a manifest supplies a digest, `expected_sha256` gives that reference and `checksum_status` is `verified` after a match. A range-read grid records its URL, observed size, and strong ETag under `grid.moo`. For a manifest-pinned grid read by ranges, `checksum_status` is `not_checked` and `sha256` is omitted. If an index was used, `inputs.files["grid.moo.index"]` records its identity and digest. URL provenance omits user information, query strings, and fragments.

The tests exercise synthesis with small, synthetic PFANT inputs and in-process HTTP responses.

SynSP is distributed under the GNU GPL. Consult GoFANT’s [dataset provenance and upstream attribution](https://github.com/mssr87/gofant/blob/v0.1.0/docs/datasets.md) for the individual datasets.
