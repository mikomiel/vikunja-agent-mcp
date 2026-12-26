# The program and the licenses come from the released Linux wheels in dist/, so the image
# holds the same program as PyPI. Nothing is compiled here.

# Runs on the platform of the builder, so a build for another platform needs no emulation.
FROM --platform=$BUILDPLATFORM docker.io/library/alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS unpack
ARG TARGETARCH
COPY dist/ /dist/
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) arch=x86_64 ;; \
      arm64) arch=aarch64 ;; \
      *) echo "no wheel for $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    mkdir /wheel /out; \
    unzip -q /dist/*-manylinux_*_"$arch".whl -d /wheel; \
    cp /wheel/*.data/scripts/vikunja-agent-mcp /out/program; \
    cp -r /wheel/*.dist-info/licenses /out/licenses; \
    chmod 0755 /out/program

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
# The MCP registry accepts the image only with the name of server.json in the first label.
LABEL io.modelcontextprotocol.server.name="io.github.mikomiel/vikunja-agent-mcp" \
      org.opencontainers.image.title="vikunja-agent-mcp" \
      org.opencontainers.image.description="MCP server that gives agents an issue workflow on Vikunja" \
      org.opencontainers.image.source="https://github.com/mikomiel/vikunja-agent-mcp" \
      org.opencontainers.image.licenses="Apache-2.0 AND BSD-3-Clause AND MIT"
COPY --from=unpack /out/program /usr/local/bin/vikunja-agent-mcp
COPY --from=unpack /out/licenses /usr/share/doc/vikunja-agent-mcp
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/vikunja-agent-mcp"]
