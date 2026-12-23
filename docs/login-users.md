# Go server login, users, and library scan

The Go server provides Subsonic login checks, local user management, library
scanning, author/book/chapter browsing, search, and audio streaming.

## Set up the server

Building the server requires Go 1.27.4 or newer, CGO enabled, and a C compiler.

The server stores its database in `BOOKSONIC_DATA_DIR` (default: `./data`).
This must be a writable data location, separate from the audiobook library.

Generate a secure key with `openssl rand -hex 32`. Prefer saving the result in
a file that only the server's operating-system account can read, then set
`BOOKSONIC_CREDENTIAL_KEY_FILE` to that file's path. The file must contain the
64-character hexadecimal key and should have owner-only permissions (for
example, `chmod 600 /secure/path/booksonic-key`). If both key settings are
present, the file is used. The older `BOOKSONIC_CREDENTIAL_KEY` environment
setting remains available as a fallback, but environment values can be easier
for other local processes to inspect.

Keep a secure backup of the key separate from the database backup. The server
needs the same key every time it starts; losing it makes stored passwords
unreadable. Replacing the key also makes existing stored passwords unreadable.
This version has no automatic key-rotation tool, so do not replace the key
until you have a tested migration/recovery plan. Do not put the key in this
file or commit it.

The server listens on `127.0.0.1:4041` by default. Set `BOOKSONIC_ADDR` to
change the listen address. If you expose it to a network, put it behind a
trusted HTTPS reverse proxy; the Go server itself serves HTTP only. Set
`BOOKSONIC_LIBRARY_DIR` to the audiobook folder the server should scan. For
local API tests, this can point to `./testdata/library`.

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

Start the server with `go run ./cmd/booksonic serve`. Open
`http://localhost:4041/admin/` on the server computer and log in with an
administrator account. Select a user under **Current users** to change their
role or password or remove them; you can also add users and start library
scans. Removing a user also deletes their bookmarks. The last administrator
cannot be removed or changed to a listener.
The page shows author folders, book folders, and audio files from the last
completed scan, including after a server restart. Refresh it to update scan
progress. Changing your own password, removing your own account, or changing
your own role to listener signs you out, and
restarting the server ends all web sessions. The library folder is still
configured through `BOOKSONIC_LIBRARY_DIR`.

A scan is not saved if it finds no audio files in a library that had some, or
if more than half of the known files are missing from a library of 20 or more.
This protects bookmarks when the audiobook folder is disconnected. Moved and
renamed files count as missing. If the files were removed on purpose, the
administration page offers a one-time scan that removes them and their
bookmarks after you confirm. Subsonic clients cannot start that kind of scan.

Use HTTPS for the administration page when connecting from another device;
the browser session cookie is restricted to HTTPS except on localhost.
If HTTPS is terminated by a reverse proxy, configure it to send a standard
`Forwarded`, `X-Forwarded-Proto`, or `X-Forwarded-Host` header.
Do not expose a test server with real passwords or private library data.

The login endpoint supports Subsonic plain-password and token authentication
in XML and JSON.
The library scan reads supported audio files from the configured folder and
saves the folder tree and audio tags in SQLite. It skips hidden entries and
symbolic links. It uses `ffprobe` from FFmpeg 6 or newer (included in the
Docker image) to read chapter durations. Install it on the server's `PATH`
and rescan an existing library to populate durations. If a duration cannot be
read, the scan logs explain the failure; a previously saved duration is kept
only when the file has not changed. Files that `ffprobe` cannot read are listed
on the administration page (up to 200, with the full total) until a later scan
can read them or they are removed. Nothing is listed for scans made without
`ffprobe`. Book artwork is served from image files
in the book's folder or its parent folder (for example, `cover.jpg`); a generic
image is returned when no artwork is available. Plain-password login sends the
password over the connection, so network access must use HTTPS through the
reverse proxy.

## Manage book covers

After scanning, open **Book covers** in the administrator panel to browse or
filter for books without artwork. Open a book, edit its title and optional
author, and explicitly search Open Library. Search terms are sent to Open
Library; result previews connect your browser to its cover service. Saving
some covers also downloads the image from Internet Archive. Results
link to Open Library, whose cover-use guidelines and applicable rights should
be considered before publicly displaying artwork.

Selecting a result stores a copy in the SQLite database under
`BOOKSONIC_DATA_DIR`; include the database in backups. The selection overrides
folder artwork for the book and its chapters without writing to the library.
**Restore original artwork** removes the selection and falls back to existing
folder art, or the generic image if there is none. Selections survive scans,
server restarts, and a book temporarily disappearing from the scan. Moving
or renaming a book folder or changing the configured library root changes its
identity, so its previous selection will no longer be applied automatically.

## Audio transcoding

Install FFmpeg with the `libmp3lame` and `libopus` encoders and make `ffmpeg`
available on the server's `PATH`. Clients can request `format=mp3` or
`format=opus`, and can use `maxBitRate` (in kbps) to limit the output. Without
a requested format, limit, or time offset, the original audio is streamed;
`format=raw` always streams the original. MP3 is the default when only a
bitrate limit or time offset is requested. `timeOffset` seeks in seconds for
transcoded streams.
Transcoded streams do not support HTTP byte ranges; raw streams still do. The
server stops FFmpeg when the listener disconnects or after 8 hours. By default,
up to eight audio streams or downloads can run at a time; additional requests
receive HTTP 503 until a transfer slot becomes available. Deployment limits
can be adjusted with environment settings described in `DEPLOY.md`.

For offline listening, `/rest/download` returns the original chapter file as
an attachment and supports byte-range requests. Whole-folder ZIP downloads
are not supported.

## Check login and browsing with the API tests

Start the Go server with `BOOKSONIC_LIBRARY_DIR` set to the test library, then
follow [`apitests/README.md`](../apitests/README.md) to run `make apitest`.
It checks login, scanning, folder browsing, search, media, bookmarks, and
missing-file handling. Set `BOOKSONIC_SECOND_USER` and
`BOOKSONIC_SECOND_PASSWORD` for a second test account to check user isolation.
`make apitest-new` additionally runs the focused media and transcoding tests,
which require FFmpeg.
