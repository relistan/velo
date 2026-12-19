# syntax=docker/dockerfile:1

# Velo's shipping image (SPEC §17, §20): build the SPA first so the Go binary
# embeds real assets, compile one static binary, then keep only that binary in
# a distroless runtime.

FROM node:24-bookworm-slim AS web

WORKDIR /src/web

COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund

COPY web/ ./
RUN npm run build

FROM golang:1.26-bookworm AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
COPY --from=web /src/web/dist ./web/dist

RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/velo ./cmd/velo \
    && mkdir -p /out/data \
    && : > /out/data/.keep

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/velo /usr/local/bin/velo
COPY --from=build --chown=65532:65532 /out/data /var/lib/velo
COPY --chown=65532:65532 velo.toml.example /etc/velo/velo.toml.example

USER 65532:65532
VOLUME ["/var/lib/velo"]
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/velo"]
CMD ["-config", "/etc/velo/velo.toml"]
