# Built by GitHub Actions (.github/workflows/image.yml), not on the server:
# compiling the pure-Go SQLite driver needs more RAM than a 1 GB VM has.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/training . \
 && mkdir -p /out/data

# Run: a ~15 MB image with just the binary.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/training /training
COPY --from=build --chown=65532:65532 /out/data /data
ENV DB_PATH=/data/training.db ADDR=:8080
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/training"]
