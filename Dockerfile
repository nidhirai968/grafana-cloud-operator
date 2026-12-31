# Build stage. It runs on the build machine's own architecture and
# cross-compiles, so multi-arch builds need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS builder
ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /workspace

# Copy go.mod and go.sum first for layer caching
COPY go.mod go.sum ./
RUN go mod download

COPY main.go main.go
COPY api/ api/
COPY controller/ controller/
COPY internal/ internal/
# Dry-run embeds the CRDs to validate resources the way the API server does.
COPY config/crd/bases/ config/crd/bases/

# CGO disabled for a static binary; -trimpath and -s -w for a smaller,
# reproducible build.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o manager .

# Runtime stage: distroless, no shell or package manager.
FROM gcr.io/distroless/static:nonroot

WORKDIR /
COPY --from=builder /workspace/manager .
USER 65532:65532

ENTRYPOINT ["/manager"]
