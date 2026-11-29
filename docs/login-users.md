# Go server login, users, and library scan

The Go server provides Subsonic login checks, local user management, library
scanning, author/book/chapter browsing, and search across those entries.
Playback is not connected yet.

## Set up the server

Building the server requires Go 1.21 or newer, CGO enabled, and a C compiler.

The server stores its database in `BOOKSONIC_DATA_DIR` (default: `./data`).
This must be a writable data location, separate from the audiobook library.

Generate a secure key with `openssl rand -hex 32`, then set
`BOOKSONIC_CREDENTIAL_KEY` to that 64-character hexadecimal value. Keep it
outside the repository and back it up securely. The server needs the same key
every time it starts; changing or losing it makes existing encrypted
passwords unreadable. Do not put the key in this file or commit it.

The server listens on port `4041` by default. Set `BOOKSONIC_ADDR` to change
the listen address. Set `BOOKSONIC_LIBRARY_DIR` to the audiobook folder the
server should scan. For local API tests, this can point to
`./testdata/library`.

## Add and manage users

Add the first account as an administrator. The command reads the password from
standard input, so it is not included in the command arguments:

```sh
read -r -s -p "Administrator password: " BOOKSONIC_USER_PASSWORD
printf '\n'
printf '%s\n' "$BOOKSONIC_USER_PASSWORD" | go run ./cmd/booksonic user add --username admin --admin
unset BOOKSONIC_USER_PASSWORD
```

Add regular accounts the same way, without the `--admin` option. List accounts
with `go run ./cmd/booksonic user list`. Remove an account with
`go run ./cmd/booksonic user remove --username NAME --confirm`. The last
administrator cannot be removed.

Start the server with `go run ./cmd/booksonic serve`. The login endpoint
supports Subsonic plain-password and token authentication in XML and JSON.
The library scan reads supported audio files from the configured folder and
saves the folder tree and audio tags in SQLite. It skips hidden entries and
symbolic links. Book artwork is served from image files in the book's folder
or its parent folder (for example, `cover.jpg`); a generic image is returned
when no artwork is available. Plain-password login sends the password over
the connection, so use HTTPS when connecting through a network.

## Check login and browsing with the API tests

Start the Go server with `BOOKSONIC_LIBRARY_DIR` set, then set `BOOKSONIC_USER`
and `BOOKSONIC_PASSWORD` for an administrator test account and run
`make apitest-new`. It checks login, scanning, folder browsing, and search
against `http://localhost:4041`; it does not run the old server or modify the
API test files. The full `make apitest` target remains for later, once playback
and other endpoints are implemented.
