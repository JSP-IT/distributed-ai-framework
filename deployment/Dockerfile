# syntax=docker/dockerfile:1
# Two images from one file: --target controller and --target agent. Build from the root of the repository:
#   docker build -f deployment/Dockerfile --target controller -t daf-controller .
FROM --platform=$BUILDPLATFORM node:26-alpine AS console
WORKDIR /src/dashboard
COPY dashboard/package.json dashboard/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY dashboard ./
RUN npm run build && node scripts/check-licenses.mjs --texts /console-licenses.txt

FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=console /src/dashboard/dist ./dashboard/dist
COPY --from=console /console-licenses.txt /tmp/
RUN mkdir -p /out/licenses && cp LICENSE NOTICE /out/licenses/ \
  && go run ./scripts/licenses -o /out/licenses/THIRD-PARTY-LICENSES.txt /tmp/console-licenses.txt
ARG TARGETOS TARGETARCH VERSION=0.2.0-dev
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOFLAGS=-trimpath
RUN go build -ldflags "-s -w -X github.com/JSP-IT/distributed-ai-framework/internal/version.Version=$VERSION" \
      -o /out/ ./controller/cmd/daf-controller ./agent/cmd/daf-agent ./client/cmd/dafctl \
  && mkdir -p /out/data /out/root/tmp && chmod 1777 /out/root/tmp

FROM scratch AS controller
COPY --from=build /out/daf-controller /out/dafctl /usr/local/bin/
COPY --from=build /out/licenses /licenses
USER 65532:65532
ENV DAF_HTTP_ADDR=:8520
EXPOSE 8520 8521
HEALTHCHECK --interval=10s --timeout=4s --start-period=30s --start-interval=1s CMD ["/usr/local/bin/daf-controller", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/daf-controller"]

FROM scratch AS agent
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/daf-agent /usr/local/bin/
COPY --from=build --chown=65532:65532 /out/data /var/lib/daf-agent
COPY --from=build /out/root /
COPY --from=build /out/licenses /licenses
USER 65532:65532
ENV DAF_AGENT_CONFIG=/etc/daf-agent/agent.yaml DAF_DATA_DIR=/var/lib/daf-agent
VOLUME /var/lib/daf-agent
ENTRYPOINT ["/usr/local/bin/daf-agent"]
CMD ["run"]
