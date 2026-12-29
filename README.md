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

See the [usage guide](docs/usage.md) for the dataset browser, offline workflows, custom PFANT inputs, and output details.
