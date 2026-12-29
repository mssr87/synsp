# SynSP

SynSP synthesizes stellar spectra from the command line using [GoFANT](https://github.com/mssr87/gofant).

## Setup

From this repository, build with Go 1.27.5 or later.

```sh
go build -o synsp ./cmd/synsp
```

## Quick start

Run Arcturus with its pinned `v1.0.0` preset. SynSP retrieves the inputs and writes `spectrum.csv` and `run.json` to the new output directory.

```sh
./synsp synth --preset arcturus --out ./arcturus-run
```

To generate an editable configuration, run `./synsp init` and save `experiment.yaml`. For a non-interactive setup, run `./synsp init --preset arcturus --out experiment.yaml`.

```sh
# Edit experiment.yaml, then synthesize.
./synsp synth --config experiment.yaml --out ./experiment-run
```

See the [usage guide](docs/usage.md) for configuration, datasets, and offline workflows.
