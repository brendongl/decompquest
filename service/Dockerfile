# DecompQuest report and totals service. Build from the repository root:
#   docker build -f service/Dockerfile -t decompquest-service .
FROM golang:1.22-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY internal ./internal
COPY service ./service
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/service ./service && mkdir -p /out/data

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/service /service
COPY registry/projects.json /projects.json
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
ENV DQ_DATA=/data DQ_PROJECTS=/projects.json DQ_LISTEN=:8080
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 CMD ["/service", "-check"]
ENTRYPOINT ["/service"]
