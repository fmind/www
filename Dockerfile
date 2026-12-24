# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
# check=error=true
# Docs: https://docs.docker.com/reference/dockerfile/
FROM scratch AS tailwind-amd64
ADD --chmod=0755 --checksum=sha256:d934e20381ef90291436f6026f7345db1ecaa3f431785a3f0f941f72c0786373 \
  https://github.com/dobicinaitis/tailwind-cli-extra/releases/download/v2.10.35/tailwindcss-extra-linux-x64 \
  /tailwindcss-extra

FROM scratch AS tailwind-arm64
ADD --chmod=0755 --checksum=sha256:a7e0f2ea7e639ebef82d16c40819764d42bdb2d79c30ea3df1a2c783b4d6004a \
  https://github.com/dobicinaitis/tailwind-cli-extra/releases/download/v2.10.35/tailwindcss-extra-linux-arm64 \
  /tailwindcss-extra

# hadolint ignore=DL3006 # trivy:ignore:DS-0001
FROM tailwind-${BUILDARCH} AS tailwind

FROM --platform=$BUILDPLATFORM golang:1.27-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
ARG TARGETOS
ARG TARGETARCH
ENV GOTOOLCHAIN=local
WORKDIR /src
COPY --from=tailwind /tailwindcss-extra /usr/local/bin/tailwindcss-extra
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
  go mod download
COPY . /src
RUN --mount=type=cache,target=/go/pkg/mod \
  --mount=type=cache,target=/root/.cache/go-build \
  tailwindcss-extra -i assets/css/input.css -o static/dist/styles.css --minify \
  && go build -o /tmp/www-ops ./cmd/www-ops \
  && ver="$(/tmp/www-ops version)" \
  && CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" go build -trimpath -ldflags="-s -w -X main.version=${ver}" -o /out/www ./cmd/www \
  && /tmp/www-ops assets-manifest static /out/static-hashes.json \
  && rm -f /tmp/www-ops \
  && find /src/content /src/static /out/static-hashes.json \
    ! -type l \( ! -perm -0444 -o -perm /0022 -o \( -type d ! -perm -0111 \) \) \
    -exec chmod u=rwX,go=rX {} +

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS runner
ENV ENVIRONMENT=production
ENV HOST=0.0.0.0
WORKDIR /app
COPY --from=build /out/www /www
COPY --from=build /src/content /app/content
COPY --from=build /src/static /app/static
COPY --from=build /out/static-hashes.json /app/static-hashes.json
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/www"]
