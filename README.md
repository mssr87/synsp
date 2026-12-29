# SynSP

SynSP synthesizes stellar spectra from the command line using [GoFANT](https://github.com/mssr87/gofant).

## Setup

From this repository, build with Go 1.27.5 or later.

```sh
go build -o synsp ./cmd/synsp
```

See the [distribution guide](docs/distribution.md) for standalone binaries, checksums, and Docker.

## Quick start

Run Arcturus with its pinned `v1.0.0` preset. SynSP retrieves the inputs and writes `spectrum.csv` and `run.json` to the new output directory.

```sh
./synsp synth --preset arcturus --out ./arcturus-run
```

To create an editable experiment file, run `./synsp init` and save `experiment.yaml`. For a non-interactive setup, run `./synsp init experiment.yaml --preset arcturus`.

```sh
# Edit experiment.yaml, then synthesize.
./synsp synth experiment.yaml --out ./experiment-run
```

Pass several YAML files to synthesize multiple experiments in one invocation, or use a CSV to vary parameters from one experiment.

```sh
./synsp synth experiments/*.yaml --workers 8 --concurrent-targets 2 --out ./results
./synsp synth experiment.yaml --targets targets.csv --out ./exploration
```

See the [usage guide](docs/usage.md) for experiment files, target CSVs, datasets, and offline workflows.
