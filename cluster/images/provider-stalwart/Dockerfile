FROM gcr.io/distroless/static@sha256:d9f9472a8f4541368192d714a995eb1a99bab1f7071fc8bde261d7eda3b667d8

ARG TARGETOS
ARG TARGETARCH

COPY bin/$TARGETOS\_$TARGETARCH/provider /usr/local/bin/provider-stalwart
COPY licenses /licenses

USER 65532
ENTRYPOINT ["provider-stalwart"]
