# Go Audiobook Server Security Audit

**Audit date:** 2026-11-29  
**Scope:** Go server under `cmd/booksonic` and `internal/`. The repository also contains a separate, legacy Java/Airsonic application; Docker findings are scoped accordingly.  
**Final validation:** `go test ./...`, `go test -race ./...`, `go vet ./...`, and `go build ./cmd/booksonic` passed. `govulncheck ./...` reported no vulnerabilities. `make apitest-new` passed twice in succession against an isolated test server. The Go Docker image rebuilt successfully and runs as UID 10001, exposing only port 4041. `gosec` 2.30.0 reported no new findings compared with the session-start baseline: findings decreased from 9 to 5. The remaining findings are pre-existing (Subsonic's required MD5 token, existing ID3/contrib file handling, and contrib file permissions). The latest GitHub Actions run available was successful but predates these local commits.

## 1. Login and REST authentication

**Verdict: PASS — all recognized REST endpoints require authentication.**

`RESTHandler.ServeHTTP` resolves only recognized `/rest/` endpoints, then authenticates before dispatching any of them, including `ping` and media endpoints ([internal/server/rest.go](internal/server/rest.go#L142), [internal/server/rest.go](internal/server/rest.go#L168), [internal/server/rest.go](internal/server/rest.go#L231)). Requests to unknown endpoint names return 404 rather than exposing a REST operation. `startScan` additionally checks the authenticated user’s administrator flag.

The REST protocol accepts credentials or tokens in query parameters; their transport and logging exposure is covered in item 8.

## 2. Password storage and encryption key

**Verdict: PARTLY FIXED — protected key-file handling added; reversible storage accepted for protocol compatibility.**

- **Medium — Reversible password storage remains necessary for Subsonic token compatibility. ACCEPTED.** The server must recover a saved password to compute the current Subsonic login token. Passwords remain encrypted with AES-GCM in SQLite. A protected key file is now preferred via `BOOKSONIC_CREDENTIAL_KEY_FILE`; startup rejects files readable or writable by group or other users. The existing `BOOKSONIC_CREDENTIAL_KEY` environment fallback remains available as requested. Keep the key separate from database backups. Losing or replacing it makes saved passwords unreadable; automated key rotation is not available. **Key-file mitigation commit:** `4534330c` (`Protect credential key with a secret file`). **Accepted residual risk:** this protocol-compatible design is reversible; anyone who obtains both the database and key can recover passwords.

## 3. File access outside the library

**Verdict: FIXED — media files are opened relative to the already-open library root.**

REST media access takes a numeric catalog ID, not a user-supplied path. Existing tests cover traversal attempts, absolute paths, and external symlinks.

- **Low — TOCTOU race between path validation and opening. FIXED in commit `ef1f0b8c` (`Prevent library path swap escapes`).** Audio and cover-art files are opened relative to an open `os.Root`; a concurrent path-swap regression test verifies that an outside file cannot be opened.

## 4. ffmpeg and command execution

**Verdict: PASS — no request-to-shell injection found; timeout and process cleanup are present.**

The only command is `ffmpeg` invoked directly with `exec.CommandContext`, not through a shell. Format is allow-listed, bitrate and offset are parsed as integers, and media is supplied on stdin; request text is not interpolated into an executable or arbitrary option. The timeout is now 8 hours, and request cancellation still stops the process. The timeout and concurrency controls were fixed in commit `12c78b49` (`Limit concurrent streams and transcodes`).

The remaining execution behavior is unchanged.

## 5. SQL construction

**Verdict: PASS — no SQL injection path found.**

SQL statements use placeholders for user-, request-, and library-derived values throughout the user, bookmark, and library stores ([internal/store/sqlite.go](internal/store/sqlite.go#L121), [internal/store/bookmarks.go](internal/store/bookmarks.go#L14), [internal/store/library.go](internal/store/library.go#L176)). The few concatenated fragments are fixed column lists or fixed SQL text; search input is escaped for `LIKE` and still passed as a bound parameter ([internal/store/library.go](internal/store/library.go#L194), [internal/store/library.go](internal/store/library.go#L238)).

## 6. Web page: CSRF, cookies, administrator checks, and XSS

**Verdict: PASS — no direct web-page finding identified.**

The admin UI issues a random CSRF token per server-side session and checks it on every POST, including login; session IDs are random, HttpOnly, SameSite=Strict, and use Secure when the request appears HTTPS/non-local ([internal/server/admin.go](internal/server/admin.go#L119), [internal/server/admin.go](internal/server/admin.go#L384), [internal/server/admin.go](internal/server/admin.go#L399)). Each authenticated request reloads the account and checks both administrator status and the credential version ([internal/server/admin.go](internal/server/admin.go#L137)). The templates use Go `html/template`, which escapes interpolated values, and responses set a restrictive CSP ([internal/server/admin.go](internal/server/admin.go#L85), [internal/server/admin.go](internal/server/admin.go#L295), [internal/server/admin.html](internal/server/admin.html#L1)).

The REST API has GET operations that modify bookmarks/start scans, but REST authentication is query-credential based rather than ambient browser-cookie authentication; no unauthenticated cookie-based CSRF path was found. Query credential exposure is addressed in item 8.

## 7. Request, login, and stream limits

**Verdict: FIXED — login state and active transfer resources are bounded.**

- **Medium — Login-attempt state could be exhausted using attacker-chosen usernames. FIXED in commit `f5dedb57` (`Prevent login limiter exhaustion`).** Overlong usernames are rejected before limiter state is recorded, and a full limiter evicts an expiring entry rather than refusing every new key.
- **Medium — Streams and transcodes were not bounded. FIXED in commit `12c78b49` (`Limit concurrent streams and transcodes`).** Defaults are 10 streams per user/20 total and 2 transcodes per user/4 total; the transcode timeout is 8 hours, and HTTP request headers are limited to 16 KiB. Settings can be adjusted with validated environment values. No write timeout was added, as requested; stream concurrency and timeout limits address the selected risk without terminating long audiobook downloads.

Admin POST bodies are capped at 8 KiB ([internal/server/admin.go](internal/server/admin.go#L119)); REST handlers accept GET, plus HEAD for streaming/download. Search result counts are capped at 500 ([internal/server/rest.go](internal/server/rest.go#L468)).

## 8. Errors, logs, and credential exposure

**Verdict: ONE MITIGATED BY DEPLOYMENT, ONE FIXED.**

- **Medium — REST passwords/tokens use query parameters and the Go server does not provide TLS. MITIGATED BY DEPLOYMENT, DOCUMENTED; not fixed inside the server.** Access it only through HTTPS using Tailscale Serve for private access or Caddy for public access. The new [DEPLOY.md](DEPLOY.md) documents both options and a Caddy access-log filter that hides the entire request URI. Keep port 4041 bound to loopback and do not expose it directly. **Documentation commit:** `507b2bb4` (`Document HTTPS deployment and query redaction`). The client protocol still puts credentials in URLs, so the proxy must remain trusted and HTTPS must be used.
- **Low — Internal error logs could include absolute library paths. FIXED in commit `55d3ecf0` (`Redact library paths from error logs`).** Scanner errors redact the configured root, and media diagnostics use library-relative paths. A regression test verifies that a malformed audio file does not reveal the absolute library location.

## 9. Docker and deployment

**Verdict: Go deployment added; legacy Dockerfile issue ACCEPTED as out of scope.**

- **Medium — The legacy Java/Airsonic Dockerfile runs as root and declares extra ports. ACCEPTED as out of scope.** Per the requested scope, `install/docker/Dockerfile` and the legacy `compose.yaml` were not changed. This applies only if that separate legacy image is built/run; do not treat it as the Go deployment.

**Go server deployment fixed:** the root [Dockerfile](Dockerfile) builds with Go 1.27.4 and runs as UID 10001, exposing only port 4041 (commit `49dc953c`). The new [compose.go.yaml](compose.go.yaml) binds that port to loopback and mounts the library read-only (commit `afb11720`). The original [compose.yaml](compose.yaml) remains unchanged.

## 10. Dependencies (`govulncheck`)

**Verdict: FIXED — Go 1.27.4 or newer is selected for all Go builds.**

- **Medium — GO-2026-6859: HTTP/1 server crash due to a `MaxBytesReader` header race. FIXED in commit `49dc953c` (`Fix GO-2026-6859 with Go 1.27.4`).** `go.mod` and the Go Docker build use Go 1.27.4. GitHub Actions selects its Go version from `go.mod`; no dev container was present. The final `govulncheck ./...` run reported no vulnerabilities.

## Overall

The REST authentication checks, SQL parameterization, ffmpeg argument handling, and admin-page protections remain sound. Fixed items have the associated commit IDs above. Accepted residual risks are reversible password storage for Subsonic token compatibility, the server's reliance on a trusted HTTPS proxy or Tailscale Serve, and the unchanged legacy Java/Airsonic Dockerfile. The audit and deployment guide were updated; `apitests` and the legacy Docker files were not modified.
