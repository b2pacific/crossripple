FROM golang:1.27-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /crossripple ./cmd/crossripple

FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates && rm -rf /var/lib/apt/lists/*
COPY --from=build /crossripple /usr/local/bin/crossripple
# The texts of issues are kept here. Every container that reads them needs it.
RUN install -d -o 65532 -g 65532 /data
VOLUME /data
USER 65532:65532
ENV ADDR=0.0.0.0:8080 XDG_CACHE_HOME=/data
EXPOSE 8080
ENTRYPOINT ["crossripple"]
CMD ["serve"]
