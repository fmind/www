# check=error=true
# Docs: https://docs.docker.com/reference/dockerfile/
# One stage per architecture: BuildKit builds only the stage TARGETARCH selects, so each
# build downloads just the Tailwind binary it runs.
FROM scratch AS tailwind-amd64
ADD --chmod=0755 --checksum=sha256:d934e20381ef90291436f6026f7345db1ecaa3f431785a3f0f941f72c0786373 \
  https://github.com/dobicinaitis/tailwind-cli-extra/releases/download/v2.10.35/tailwindcss-extra-linux-x64 \
  /tailwindcss-extra

FROM scratch AS tailwind-arm64
ADD --chmod=0755 --checksum=sha256:a7e0f2ea7e639ebef82d16c40819764d42bdb2d79c30ea3df1a2c783b4d6004a \
  https://github.com/dobicinaitis/tailwind-cli-extra/releases/download/v2.10.35/tailwindcss-extra-linux-arm64 \
  /tailwindcss-extra

# Linters cannot resolve a stage name built from TARGETARCH and read it as an untagged
# image; both candidates are the pinned, checksummed local stages above.
# hadolint ignore=DL3006 # trivy:ignore:DS-0001
FROM tailwind-${TARGETARCH} AS tailwind

# Both build and runtime stay on Debian 13 (Trixie); runtime ships distroless cc-debian13.
FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS build
ENV UV_COMPILE_BYTECODE=1
ENV UV_LINK_MODE=copy
ENV UV_PYTHON_INSTALL_DIR=/python
ENV UV_PYTHON_PREFERENCE=only-managed
WORKDIR /app
COPY --from=ghcr.io/astral-sh/uv:0.13.13@sha256:b22461f453ec935bce4a4c3f81f6a0b108868936a28d19ba268187a561bb27af /uv /bin/
COPY --from=tailwind /tailwindcss-extra /usr/local/bin/tailwindcss-extra
# Install pinned standalone Python and strip vendored pip/setuptools, headers, and docs (~18 MiB + CVE removal).
RUN --mount=type=cache,target=/root/.cache/uv \
  uv python install 3.15.2 \
  && rm -rf /python/*/lib/python*/site-packages /python/*/lib/python*/ensurepip /python/*/include /python/*/share
# Fail closed if .python-version drifts instead of downloading an unstripped interpreter.
ENV UV_PYTHON_DOWNLOADS=never
RUN --mount=type=cache,target=/root/.cache/uv \
  --mount=type=bind,source=.python-version,target=.python-version \
  --mount=type=bind,source=uv.lock,target=uv.lock \
  --mount=type=bind,source=pyproject.toml,target=pyproject.toml \
  uv sync --locked --no-install-project --no-dev
COPY . /app
# Authored media may be owner-only; normalize any entry that is not already
# world-readable and non-group/other-writable without copying up clean layers.
RUN --mount=type=cache,target=/root/.cache/uv \
  uv sync --locked --no-dev --no-editable \
  && tailwindcss-extra -i assets/css/input.css -o static/dist/styles.css --minify \
  && /app/.venv/bin/python -m www.assets static static-hashes.json \
  && find /python /app/.venv /app/content /app/static /app/static-hashes.json \
    ! -type l \( ! -perm -0444 -o -perm /0022 -o \( -type d ! -perm -0111 \) \) \
    -exec chmod u=rwX,go=rX {} +

# Distroless cc-debian13 (not base-debian13) provides libgcc_s.so.1 required by uv standalone Python plus CA certs and UID 65532.
FROM gcr.io/distroless/cc-debian13:nonroot@sha256:147226966a55b5d45e282d5c504872f2b0abcc2ef2a3a7eba44f8e175f872bdd AS runner
ENV ENVIRONMENT=production
# Cloud Run and published container ports need a non-loopback listener.
ENV HOST=0.0.0.0
ENV PATH="/app/.venv/bin:$PATH"
ENV PYTHONDONTWRITEBYTECODE=1
ENV PYTHONUNBUFFERED=1
WORKDIR /app
# Keep interpreter, venv, and published content root-owned: UID 65532 can read and execute them, never rewrite them.
COPY --from=build /python /python
COPY --from=build /app/.venv /app/.venv
COPY --from=build /app/content /app/content
COPY --from=build /app/static /app/static
# Startup checks static file metadata against these build-time hashes (www.assets).
COPY --from=build /app/static-hashes.json /app/static-hashes.json
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["www"]
