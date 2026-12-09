FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:523e75d7317f946a01ec5c2be132f9b54a7440a23c82cc1c05410652921e8001 AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

ARG TARGETOS
ARG TARGETARCH

RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /feedway ./cmd/feedway

FROM scratch AS runtime

COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /feedway /feedway
COPY LICENSE /LICENSE

EXPOSE 80

USER 65532:65532

ENTRYPOINT ["/feedway"]
