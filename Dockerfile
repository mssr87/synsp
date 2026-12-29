FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS base
RUN install -d -o 65532 -g 65532 /rootfs/cache /rootfs/work \
    && install -d -m 1777 /rootfs/tmp

FROM base AS build
ENV GOTOOLCHAIN=local CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY scripts/copy-notices.sh ./scripts/
RUN go mod vendor && sh scripts/copy-notices.sh /third-party
ARG TARGETOS
ARG TARGETARCH
RUN GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -mod=vendor -trimpath -buildvcs=false \
    -ldflags="-s -w" -o /synsp ./cmd/synsp

FROM scratch AS runtime
LABEL org.opencontainers.image.source="https://github.com/mssr87/synsp" \
      org.opencontainers.image.title="SynSP" \
      org.opencontainers.image.licenses="GPL-3.0-or-later"
COPY --from=base /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY LICENSE NOTICE /usr/share/licenses/synsp/
COPY --from=base /rootfs/ /
ENV XDG_CACHE_HOME=/cache HOME=/work
USER 65532:65532
WORKDIR /work
ENTRYPOINT ["/usr/local/bin/synsp"]
CMD ["--help"]

FROM runtime AS release
ARG TARGETPLATFORM
ARG SYNSP_VERSION
ARG SYNSP_REVISION
LABEL org.opencontainers.image.version="$SYNSP_VERSION" \
      org.opencontainers.image.revision="$SYNSP_REVISION"
COPY ${TARGETPLATFORM}/synsp /usr/local/bin/synsp
COPY third-party/ /usr/share/licenses/synsp/third-party/

# The default target builds a development image directly from the checkout.
FROM runtime AS local
LABEL org.opencontainers.image.version="devel"
COPY --from=build /synsp /usr/local/bin/synsp
COPY --from=build /third-party/ /usr/share/licenses/synsp/third-party/
