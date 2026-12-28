# The release workflow builds .bin/telltale with CGO_ENABLED=0 (the SQLite driver is pure Go), so
# it runs on distroless/static, which carries the CA roots the egress proxy verifies upstreams with.
FROM gcr.io/distroless/static:nonroot

COPY .bin/telltale .bin/telltale-vault /usr/local/bin/
# Where telltale access gateway looks for plugins, and nowhere else.
COPY .bin/connection-telltale-vault /usr/local/lib/telltale/plugins/

USER 65532:65532
ENTRYPOINT ["/usr/local/bin/telltale"]
CMD ["--help"]
