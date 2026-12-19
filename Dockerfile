# syntax=docker/dockerfile:1

FROM golang:1.27.3-bookworm@sha256:dc0963f32053e4bc451d24d87e3892d42d01021b61f093e98eb95c0352bb84b0 AS builder

ENV CGO_ENABLED=0 \
    GOTOOLCHAIN=local

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN YEUTA_GO_LDFLAGS="-s -w" sh packaging/build-server.sh /out

# Static runtime image: provides CA certificates (PostgreSQL TLS), tzdata, and
# a non-root user (65532:65532) with no shell or external programs.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

COPY --from=builder /out/yeutad /usr/local/bin/yeutad
COPY --from=builder /src/LICENSE /usr/local/share/yeuta/LICENSE
COPY --from=builder /src/THIRD_PARTY_NOTICES.txt /usr/local/share/yeuta/THIRD_PARTY_NOTICES.txt

USER 65532:65532
EXPOSE 8484

ENTRYPOINT ["/usr/local/bin/yeutad"]
CMD ["-config", "/etc/yeuta/server.toml"]
