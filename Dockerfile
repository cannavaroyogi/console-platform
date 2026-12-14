# Full multi-stage build (CI / Jenkins): web → Go binary (UI embedded) → distroless.
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
ENV NEXT_TELEMETRY_DISABLED=1
RUN npm run build

FROM golang:1.24-alpine AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN rm -rf internal/webui/dist && mkdir -p internal/webui/dist
COPY --from=web /src/web/out/ internal/webui/dist/
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/devconsole ./cmd/devconsole

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=go /out/devconsole /devconsole
USER 65532:65532
EXPOSE 8080 9090
ENTRYPOINT ["/devconsole"]
