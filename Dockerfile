# DecompQuest for NAS / home servers. Dashboard on port 6420.
#   docker run -d --name decompquest -p 6420:6420 -v decompquest:/data ghcr.io/brendongl/decompquest:preview
FROM golang:1.22-bookworm AS build
WORKDIR /src
COPY . .
ARG REPOSITORY=brendongl/decompquest
ARG VERSION=0.1.0-preview
ARG UPDATE_PUBLIC_KEY=
ARG UPDATE_SEQUENCE=0
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION} -X main.previewBuild=true -X main.updatePublicKey=${UPDATE_PUBLIC_KEY} -X main.updateSequence=${UPDATE_SEQUENCE} -X main.registryURL=https://raw.githubusercontent.com/${REPOSITORY}/main/registry/projects.json -X main.projectHome=https://github.com/${REPOSITORY}" -o /out/sparecycles ./app

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl bash git procps gosu 7zip make cpp binutils-mips-linux-gnu \
    && rm -rf /var/lib/apt/lists/* && useradd -m -u 1000 spare
COPY --from=build /out/sparecycles /usr/local/bin/sparecycles
COPY tools/docker-entrypoint.sh /usr/local/bin/docker-entrypoint
ENV SPARECYCLES_DATA=/data SPARECYCLES_WORKDIR=/data/work SPARECYCLES_NO_TRAY=1 SPARECYCLES_CONTAINER=1 HOME=/data/home
RUN chmod 0755 /usr/local/bin/docker-entrypoint && mkdir -p /data/home/.claude /data/tools/bin /data/work && chown -R spare /data
VOLUME /data
EXPOSE 6420
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD curl -fsS http://127.0.0.1:6420/api/ping || exit 1
STOPSIGNAL SIGTERM
# In Docker the dashboard listens on all interfaces; requests from other machines
# count as "remote" and need the link key to control anything.
ENTRYPOINT ["/usr/local/bin/docker-entrypoint"]
CMD ["sparecycles", "--listen", "0.0.0.0", "--no-window"]
