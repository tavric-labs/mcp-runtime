FROM golang:1.27.5 AS build
WORKDIR /src

# Copy root module first to satisfy local replace directives used by the gateway module.
COPY go.mod go.sum ./
COPY api/ ./api/
COPY pkg/ ./pkg/

# Copy service module and resolve dependencies from the service directory.
COPY services/mcp-central-gateway/go.mod services/mcp-central-gateway/go.sum ./services/mcp-central-gateway/
RUN cd services/mcp-central-gateway && go mod download

# Copy service source and build from within the service module. Copying the
# whole directory (rather than *.go) picks up subpackages, embedded assets,
# and any non-Go source files added later.
COPY services/mcp-central-gateway/ ./services/mcp-central-gateway/
ARG TARGETOS
ARG TARGETARCH
RUN cd services/mcp-central-gateway && \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/mcp-central-gateway .

FROM gcr.io/distroless/static-debian12
WORKDIR /app
COPY --from=build --chown=65532:65532 /out/mcp-central-gateway /app/mcp-central-gateway
EXPOSE 8092
USER 65532:65532
ENTRYPOINT ["/app/mcp-central-gateway"]
