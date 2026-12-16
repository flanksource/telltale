# The release workflow builds .bin/telltale with CGO_ENABLED=0 (the SQLite driver is pure Go), so
# it runs on distroless/static, which carries the CA roots the egress proxy verifies upstreams with.
FROM gcr.io/distroless/static:nonroot

COPY .bin/telltale /usr/local/bin/telltale

USER 65532:65532
ENTRYPOINT ["/usr/local/bin/telltale"]
CMD ["--help"]
