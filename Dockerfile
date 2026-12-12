FROM golang:1.27.4-alpine AS build

RUN apk add --no-cache build-base

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/booksonic ./cmd/booksonic

FROM alpine:3.22

RUN apk add --no-cache ca-certificates ffmpeg \
    && addgroup -S booksonic \
    && adduser -S -D -H -u 10001 -G booksonic booksonic \
    && mkdir /data /library \
    && chown booksonic:booksonic /data

COPY --from=build /out/booksonic /usr/local/bin/booksonic

ENV BOOKSONIC_ADDR=0.0.0.0:4041 \
    BOOKSONIC_DATA_DIR=/data

USER 10001:10001

EXPOSE 4041

ENTRYPOINT ["booksonic", "serve"]
