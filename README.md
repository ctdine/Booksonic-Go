# Booksonic Go

Booksonic Go is a self-hosted audiobook server written in Go. It lets you
browse an existing audiobook library and listen with a compatible Subsonic
client, such as Ultrasonic.

## Features

- Browse and search an author/book/chapter folder library.
- Stream original audio or transcode to MP3 or Opus with FFmpeg.
- Show chapter durations after scanning with `ffprobe` from FFmpeg 6 or newer.
- Download individual chapters, view cover art, and save per-user bookmarks.
- Add and remove users, change passwords and roles, and start scans from an
  administrator page.
- Search Open Library for book covers and select or restore artwork from the
  administrator page.
- Store accounts, bookmarks, library metadata, and selected covers in SQLite;
  audio files and original artwork stay in your library.

Booksonic Go implements a subset of the Subsonic API. It does not provide a
full web listening interface or whole-folder ZIP downloads.

## Quick start

These commands use Bash. You need Go 1.27.4 or newer, CGO, a C compiler, and
OpenSSL. Install FFmpeg with the `libmp3lame` and `libopus` encoders if you
want transcoding.

1. Clone the repository and configure your library and data locations:

   ```bash
   git clone https://github.com/ctdine/Booksonic-Go.git
   cd Booksonic-Go

   export BOOKSONIC_LIBRARY_DIR="/path/to/audiobooks"
   export BOOKSONIC_DATA_DIR="$HOME/.local/share/booksonic"
   export BOOKSONIC_CREDENTIAL_KEY_FILE="$HOME/.config/booksonic/credential-key"

   mkdir -p "$BOOKSONIC_DATA_DIR" "$(dirname "$BOOKSONIC_CREDENTIAL_KEY_FILE")"
   if [ ! -e "$BOOKSONIC_CREDENTIAL_KEY_FILE" ]; then
     (umask 077; openssl rand -hex 32 > "$BOOKSONIC_CREDENTIAL_KEY_FILE")
   fi
   ```

   The key encrypts stored credentials. Keep a secure backup separate from
   the database, and never commit or replace it: losing it makes existing
   passwords unreadable.

2. Create the first administrator. The password is read from standard input:

   ```bash
   read -r -s -p "Administrator password: " BOOKSONIC_USER_PASSWORD
   printf '\n'
   printf '%s\n' "$BOOKSONIC_USER_PASSWORD" |
     go run ./cmd/booksonic user add --username admin --admin
   unset BOOKSONIC_USER_PASSWORD
   ```

3. Start the server:

   ```bash
   go run ./cmd/booksonic serve
   ```

4. Open <http://localhost:4041/admin/>, sign in, and start a library scan.
   Then connect your Subsonic client to the server and sign in.

The server listens on `127.0.0.1:4041` by default. Set the environment
variables again when starting a new shell or configure them in your service
manager.

## Docker

The included [Compose file](compose.go.yaml) builds the server locally and
uses a non-root container with a read-only library mount. Follow the
[deployment guide](DEPLOY.md) for directory permissions, key setup, and
administrator creation.

The [publishing workflow](.github/workflows/publish-image.yml) publishes
`ghcr.io/ctdine/booksonic-go:latest` after changes to `master`, plus
commit-specific and `v*` version tags. The image targets `linux/amd64`.
Package visibility is controlled in GitHub Packages; private packages require
authentication. The included Compose file builds locally rather than pulling
this image.

## Configuration

| Environment variable | Purpose | Default |
| --- | --- | --- |
| `BOOKSONIC_LIBRARY_DIR` | Audiobook library to scan | Unset |
| `BOOKSONIC_DATA_DIR` | Writable directory for `booksonic.db` | `./data` |
| `BOOKSONIC_CREDENTIAL_KEY_FILE` | Path to an owner-only file containing a 64-character hexadecimal key | Unset |
| `BOOKSONIC_CREDENTIAL_KEY` | Hexadecimal key fallback when no key file is configured | Unset |
| `BOOKSONIC_ADDR` | HTTP listen address | `127.0.0.1:4041` |
| `BOOKSONIC_TRUSTED_PROXIES` | Reverse proxies allowed to report visitors' addresses | Unset |

A credential key is required to start the server or add a user. The key file is
preferred to the environment variable and takes precedence when both are set.
Additional settings for stream limits, transcoding, and request headers are
described in the [deployment guide](DEPLOY.md).

The library scanner ignores hidden entries and symbolic links. Install
`ffprobe` from FFmpeg 6 or newer and rescan to populate chapter durations in
an existing library. The Docker image already includes it. Cover art is read
from a book folder or its parent unless an administrator selects an
override. Searching sends the entered title and author to Open Library. See
the [user and library guide](docs/login-users.md) for cover storage and
privacy, account management, transcoding options, and scan details.

## Remote access and security

The server provides HTTP, not HTTPS, and Subsonic credentials can appear in
request URLs. Do not expose port 4041 directly to the internet. Use a trusted
HTTPS reverse proxy or private HTTPS service, and configure it not to log
full request URLs. The [deployment guide](DEPLOY.md) includes Tailscale and
Caddy examples.

## Development and testing

Run the checks used by CI:

```bash
go test -race ./...
go vet ./...
go build ./cmd/booksonic
```

For live API tests, start a server with the included test library and dedicated
test accounts; see the [API test guide](apitests/README.md).
`make apitest-new` runs the focused API and media checks. `make apitest`
runs the full API suite.

## More information

- [Project scope](SCOPE.md)
- [Contribution guidelines](CONTRIBUTING.md) and [project rules](PROJECT_RULES.md)
- [Feature coverage](COVERAGE.md) and [security audit](SECURITY_AUDIT.md)

## License

[GNU General Public License v3](LICENSE.txt).
