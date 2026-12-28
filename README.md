# SynSP

SynSP synthesizes a stellar spectrum from the shell using [GoFANT](https://github.com/mssr87/gofant) v0.1.0, a Go implementation of the [PFANT](https://github.com/trevisanj/PFANT) workflow.

## Build

With Go 1.27.5 or later, run the following from this repository.

```sh
go build -o synsp ./cmd/synsp
./synsp synth --help
```

## Synthesize a spectrum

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
- `run.json` records the run settings, sampling and units, flux geometry, selected MARCS models, software versions, and input provenance. Local files and downloaded artifacts have SHA-256 digests for the bytes read. HTTP grids are identified by their URL, pinned ETag, and size. The record also identifies files selected through explicit overrides.

With `--grid-index`, `inputs.files["grid.moo.index"]` records the index’s path or URL, byte size, and computed `sha256` digest. The grid’s URL, ETag, and observed byte size are recorded under `grid.moo`.

The tests exercise synthesis with small, synthetic PFANT inputs and in-process HTTP responses. For a live smoke check, supply a downloaded PFANT setup such as Arcturus, with a local or remotely hosted MARCS grid.

SynSP is distributed under the GNU GPL. Consult GoFANT’s [dataset provenance and upstream attribution](https://github.com/mssr87/gofant/blob/v0.1.0/docs/datasets.md) for the individual datasets.
