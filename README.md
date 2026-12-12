# Booksonic Go

Booksonic Go is a Go audiobook server built around the Subsonic API. It is
intended for listening to an existing audiobook library with clients such as
Ultrasonic, without rearranging the library for the server.

This repository also contains the older Java/Airsonic application as a
reference. The root `Dockerfile` and `compose.go.yaml` are for the Go server;
the existing `compose.yaml` and `install/docker/` files are for the legacy
application.

## What it does

- Supports multiple user accounts and Subsonic password/token authentication.
- Scans, browses, and searches audiobooks in the configured library folder.
- Streams audio, transcodes to MP3 or Opus with FFmpeg, serves cover art, and
  supports chapter downloads for offline listening.
- Provides a small administrator page for user management and library scans.
- Stores user and library metadata in SQLite; audiobook files remain in place.

The server does not provide a full web-based listening interface.

## Run locally

Build requirements: Go 1.27.4 or newer, CGO enabled, and a C compiler. Install
FFmpeg with the `libmp3lame` and `libopus` encoders if you want transcoding.

Create a data directory and a private credential-key file. Keep the key
separate from database backups:

```sh
mkdir -p data secrets
umask 077
openssl rand -hex 32 > secrets/booksonic-credential-key
chmod 600 secrets/booksonic-credential-key

export BOOKSONIC_DATA_DIR="$PWD/data"
export BOOKSONIC_CREDENTIAL_KEY_FILE="$PWD/secrets/booksonic-credential-key"
export BOOKSONIC_LIBRARY_DIR=/path/to/audiobooks
```

Create the first administrator. The password is read from standard input
rather than included in the command arguments:

```sh
read -r -s -p "Administrator password: " BOOKSONIC_USER_PASSWORD
printf '\n'
printf '%s\n' "$BOOKSONIC_USER_PASSWORD" |
  go run ./cmd/booksonic user add --username admin --admin
unset BOOKSONIC_USER_PASSWORD
```

Start the server:

```sh
go run ./cmd/booksonic serve
```

By default, the HTTP server listens on `127.0.0.1:4041`. Open
<http://localhost:4041/admin/> on the server computer to manage accounts and
library scans. The admin page is not a listening interface.

## Remote access and Docker

The server speaks HTTP and Subsonic credentials may appear in request query
strings. Do not expose port 4041 directly to the internet. Keep the Go server
on loopback and use HTTPS through a trusted reverse proxy or private HTTPS
service. Configure the proxy not to log full request URLs.

For the existing Cloudflare and Nginx Proxy Manager route, terminate TLS in
Nginx Proxy Manager and keep the Go origin reachable only by that trusted
proxy. Do not expose the Go listener directly.

For a non-root container with a read-only library mount, see
[`DEPLOY.md`](DEPLOY.md). It covers the Go Docker Compose setup, Tailscale
Serve, Caddy, secret-file permissions, and resource limits. The Go Compose
file is separate from the legacy [`compose.yaml`](compose.yaml).

## Development and tests

Run the Go checks used by CI:

```sh
go test -race ./...
go vet ./...
go build ./cmd/booksonic
```

`make apitest-new` runs API integration tests against an already-running Go
server. See [`docs/login-users.md`](docs/login-users.md) for user management,
library setup, and API test details.

## Project notes

- [`SCOPE.md`](SCOPE.md) lists the features this server is intended to provide.
- [`PROJECT_RULES.md`](PROJECT_RULES.md) records development constraints.
- [`SECURITY_AUDIT.md`](SECURITY_AUDIT.md) documents security checks and
  remediation status.

## License

This project is licensed under the [GNU General Public License v3](LICENSE.txt).
