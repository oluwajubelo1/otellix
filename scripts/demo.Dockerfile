# scripts/demo.Dockerfile — the image scripts/record-demo.sh records in.
# VHS's own image has ffmpeg, bash and the fonts. This adds Go to run the
# example, and CA certificates so it can reach the Go module proxy and the
# Anthropic API.
FROM golang:1.26 AS go

FROM ghcr.io/charmbracelet/vhs:v2.0.0
COPY --from=go /usr/local/go /usr/local/go
COPY --from=go /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
ENV PATH=/usr/local/go/bin:$PATH
