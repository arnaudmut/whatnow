FROM --platform=$BUILDPLATFORM node:24.22.3-bookworm AS web
WORKDIR /src/web
COPY web/ ./
RUN --mount=type=cache,target=/root/.npm npm ci
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web /src/web/build/ ./internal/web/dist/

ARG TARGETARCH
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath -tags timetzdata \
      -ldflags="-s -w -X main.Version=$VERSION" -o /out/whatnow ./cmd/whatnow \
    && mkdir -p /out/rootfs/data

FROM gcr.io/distroless/static-debian12:nonroot
# Docker uses this directory's ownership when it initializes a fresh volume.
COPY --from=build --chown=65532:65532 /out/rootfs/ /
COPY --from=build /out/whatnow /whatnow
USER 65532:65532
WORKDIR /data
VOLUME /data
EXPOSE 7777
ENTRYPOINT ["/whatnow"]
CMD ["serve", "-addr", "0.0.0.0:7777", "-db", "/data/whatnow.db"]
