# Installing and distributing SynSP

## Standalone binary

Once a version is published, download its archive and `SHA256SUMS` from [GitHub Releases](https://github.com/mssr87/synsp/releases). Select Linux, macOS (`darwin`), or Windows and choose `amd64` for Intel or AMD processors or `arm64` for ARM64 processors, including Apple Silicon. The binary runs independently of a Go or Fortran installation.

Check your archive's SHA-256 against the line for that filename in `SHA256SUMS`. Use `sha256sum <archive>` on Linux, `shasum -a 256 <archive>` on macOS, or `Get-FileHash -Algorithm SHA256 <archive>` in PowerShell. Extract the `.tar.gz` or `.zip`, and run the included `synsp` or `synsp.exe`. Move the executable to a directory on your `PATH` for use from other directories.

```sh
synsp version
synsp version --json
```

The version command and `run.json` use the same SynSP version, GoFANT version, and source revision when available. Release archives include the project license and third-party notices. The corresponding source archive includes vendored dependencies and a `BUILD-INFO` file that identifies the commit and toolchain. To rebuild from the source archive with that toolchain, use `CGO_ENABLED=0 go build -mod=vendor -trimpath ./cmd/synsp`.

## Docker

Build locally from a checkout with Docker Buildx.

```sh
docker buildx build --load -t synsp:local .
docker run --rm synsp:local version
```

The default Docker target builds a development binary from the checkout. The release target packages the versioned binary supplied by GoReleaser. Both targets share the same runtime stage.

For a published version, substitute its explicit image tag, such as `ghcr.io/mssr87/synsp:0.1.0`, for `synsp:local`. Versioned images target Linux AMD64 and ARM64. The image runs as a non-root user and uses `/cache/synsp` as its dataset cache. Mount the cache to reuse downloaded data across invocations. The following examples use the current host UID and GID so the executable can write to host directories.

```sh
mkdir -p data-cache results

docker run --rm --user "$(id -u):$(id -g)" \
  --mount "type=bind,src=$PWD/data-cache,dst=/cache" \
  --mount "type=bind,src=$PWD/results,dst=/work" \
  synsp:local synth --preset arcturus --out /work/arcturus

docker run --rm --network none --user "$(id -u):$(id -g)" \
  --mount "type=bind,src=$PWD/pfant-run,dst=/inputs,readonly" \
  --mount "type=bind,src=$PWD/results,dst=/work" \
  synsp:local synth --input-dir /inputs --offline --out /work/pfant-run
```

For offline preset use, first run `datasets pull examples/arcturus@v1.0.0` with the same cache mount. Then pass `--offline` to `synth`. The output parent must be writable, and the final `--out` directory must be new.

## Local release checks

Use Go at the version in `go.mod` and GoReleaser v2.13.3. Run the rehearsal from a clean checkout so the binaries and source archive describe the same commit.

```sh
goreleaser check
goreleaser release --snapshot --skip=docker --clean
```

GoReleaser writes six binary archives, a vendored source archive, and `SHA256SUMS` to `dist/`. During a rehearsal it regenerates the release inputs in `vendor/`, `third-party/`, and `BUILD-INFO`. With a local Docker daemon, omit `--skip=docker` from the snapshot command to also build both OCI images locally. To rehearse an existing stable tag, check it out and use `goreleaser release --skip=publish,docker --clean`. [GoReleaser snapshots](https://www.goreleaser.com/customization/publish/snapshots/)

When publication is authorized, create and push a stable `vMAJOR.MINOR.PATCH` tag from the default branch. Then dispatch **Publish release** from the default branch with that tag. The workflow checks the tag and runs GoReleaser once to publish the release archives, checksums, and Linux AMD64 and ARM64 images. Git tag `v0.1.0` produces image tag `0.1.0`. The workflow uses its GitHub token for the registry. [GitHub Container registry authentication](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)

After the first publish, open the SynSP package in GitHub and select **Package settings → Change visibility → Public** to enable anonymous pulls. Visibility applies to the package and its future tags. GitHub treats making a package public as permanent. [GitHub package visibility](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility#configuring-visibility-of-packages-for-your-personal-account)
