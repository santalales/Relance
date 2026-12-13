# Build: pure Go (modernc.org/sqlite), no cgo, so this works on amd64 and arm64 servers.
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY . .
RUN go mod tidy && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/training . \
 && mkdir -p /out/data

# Run: a ~15 MB image with just the binary.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/training /training
COPY --from=build --chown=65532:65532 /out/data /data
ENV DB_PATH=/data/training.db ADDR=:8080
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/training"]
