# Go Audiobook Server Security Audit

**Audit date:** 2026-12-12
**Scope:** Go server under `cmd/booksonic` and `internal/`. The repository also contains a separate legacy Java/Airsonic application; Docker findings are scoped accordingly.

## Remediation summary

| # | Severity | Finding | Status |
|---|----------|---------|--------|
| 1 | High | Default HTTP listener exposed Subsonic credentials on all interfaces | Fixed: defaults to loopback; external access requires HTTPS proxy |
| 2 | Medium | Unbounded concurrent streams and transcodes | Fixed: configurable per-user/global limits; default total stream cap is eight |
| 3 | Medium | Login-attempt state could be exhausted with attacker-chosen usernames | Fixed: usernames are bounded and the limiter evicts expired entries |
| 4 | Low | Library path validation could race a filesystem path swap | Fixed: files open relative to the library root |
| 5 | Low | Legacy Java Docker image runs as root | Accepted, legacy application is outside Go-server deployment scope |

## Finding details

### 1. High — Cleartext credentials if the listener is exposed

**Files:** `cmd/booksonic/main.go:132-138`; `internal/server/rest.go:175-186`
**Status:** Fixed for the default configuration by binding to `127.0.0.1:4041`; `TestDefaultListenAddressIsLoopback` covers the default. `BOOKSONIC_ADDR` can explicitly override this, so network exposure still requires a trusted HTTPS proxy.
**Abuse:** An on-path attacker could capture passwords or reusable tokens from Subsonic query parameters if the HTTP listener were directly reachable over an untrusted network.
**Suggested fix:** Keep the loopback default. For remote access, use the HTTPS reverse-proxy/private-service setup in `DEPLOY.md`, and prevent the proxy from logging credential-bearing request URIs.

### 2. Medium — Unbounded audio streams and transcodes

**Files:** `internal/server/limits.go:13-27,66-80`; `internal/server/rest.go:555-612`; `internal/server/transcode.go:20,81-135`
**Status:** Fixed. Defaults cap streams at eight per user and eight total, and transcodes at two per user and four total. The limits are configurable and validated. `TestConcurrentAudioTransfersAreLimited` failed before the cap and passes with the fix.
**Abuse:** A client could open many streams or transcoder processes, exhausting file descriptors, CPU, memory, or subprocess capacity.
**Suggested fix:** Keep conservative validated limits; tune the per-user/global stream and transcode settings for the deployment. The transcode timeout is eight hours.

### 3. Medium — Login-attempt state exhaustion

**Files:** `internal/auth/login.go:55-56,76-99`; `internal/users/manager.go:66`
**Status:** Fixed. Overlong usernames are rejected before creating limiter state, usernames are bounded at account creation, and a full limiter evicts an expiring entry.
**Abuse:** Repeated failed attempts with attacker-chosen usernames could otherwise fill the in-memory limiter map and prevent useful login throttling for other users.
**Suggested fix:** Preserve the username bounds and bounded/expiring limiter behavior.

### 4. Low — Library path swap race

**Files:** `internal/library/scanner.go:30-57,162,233,258`
**Status:** Fixed. Library files are opened relative to the opened `os.Root`; tests exercise path-swap confinement.
**Abuse:** A local actor able to replace a path during validation and open could otherwise redirect a media request outside the library.
**Suggested fix:** Continue using root-relative opens and retain the path-swap regression test.

### 5. Low — Legacy Java container runs as root

**File:** `install/docker/Dockerfile:1-37`
**Status:** Accepted, not changed; this image builds the legacy Java application, not the Go server.
**Abuse:** A compromise of that legacy container could have root privileges inside the container.
**Suggested fix:** If the legacy image remains deployed, move it to a non-root user and review its mounts and exposed ports.

## 1. Login and REST authentication

**Verdict: PASS — recognized REST endpoints require authentication.**

`RESTHandler.ServeHTTP` resolves recognized `/rest/` endpoints, then authenticates before dispatch, including ping and media endpoints (`internal/server/rest.go`). Unknown endpoint names return 404. The administration UI has a separate authenticated session and checks administrator status for privileged operations.

## 2. Password storage and encryption key

**Verdict: Passwords are encrypted; protected key-file support is available.**

Passwords are stored using AES-GCM in SQLite, not as plaintext. `BOOKSONIC_CREDENTIAL_KEY_FILE` is preferred; startup rejects a key file readable or writable by group or other users. `BOOKSONIC_CREDENTIAL_KEY` remains a compatibility fallback. The password must be recoverable to support Subsonic token authentication, so compromise of both the database and key can expose passwords. Keep the key separate from database backups; automated key rotation is not available.

## 3. File access outside the library

**Verdict: FIXED — media files are opened relative to the already-open library root.**

REST media access takes a numeric catalog ID, not a user-supplied path. Existing tests cover traversal attempts, absolute paths, and external symlinks. The former path-validation/open race is mitigated by opening audio and cover-art files relative to an open `os.Root`; a concurrent path-swap regression test verifies that an outside file cannot be opened.

## 4. ffmpeg and command execution

**Verdict: PASS — no request-to-shell injection found; timeout, cleanup, and concurrency limits are present.**

FFmpeg is invoked directly with `exec.CommandContext`, not through a shell. Format is allow-listed, bitrate and offset are parsed as integers, and media is supplied on stdin. The timeout is eight hours, and request cancellation stops the process. The transfer limiter also constrains active transcodes. FFmpeg still runs with the server's OS privileges; keep it patched and treat media files as untrusted if other parties can supply them.

## 5. SQL construction

**Verdict: PASS — no SQL injection path found.**

SQL statements use placeholders for user-, request-, and library-derived values in user, bookmark, and library stores. Concatenated fragments are fixed SQL text or column lists; search values remain bound parameters.

## 6. Web page: CSRF, cookies, administrator checks, and XSS

**Verdict: PASS — no direct web-page finding identified.**

The administration UI uses random server-side sessions and CSRF tokens, checks CSRF on POST requests, reloads the account and verifies administrator status, and uses Go `html/template` escaping. Session cookies are HttpOnly and SameSite=Strict, with Secure applied for HTTPS requests; responses use a restrictive content security policy.

REST bookmark and scan operations include GET endpoints that change state, but REST authentication uses explicit query credentials rather than ambient browser cookies. No unauthenticated cookie-based CSRF path was found. Keep the admin page behind HTTPS when accessed remotely.

## 7. Request, login, and stream limits

**Verdict: FIXED — login state and active transfer resources are bounded.**

- **Medium — login-attempt state exhaustion: FIXED.** Overlong usernames are rejected before limiter state is recorded, and a full limiter evicts an expiring entry rather than refusing every new key.
- **Medium — unbounded streams/transcodes: FIXED.** Default limits are eight streams per user and eight total, with at most two transcodes per user and four total. Transcodes stop after eight hours. Limits are validated and configurable with `BOOKSONIC_MAX_STREAMS_PER_USER`, `BOOKSONIC_MAX_STREAMS_TOTAL`, `BOOKSONIC_MAX_TRANSCODES_PER_USER`, `BOOKSONIC_MAX_TRANSCODES_TOTAL`, and `BOOKSONIC_TRANSCODE_TIMEOUT`.
- Request headers are limited to 16 KiB by default. Admin POST bodies are capped at 8 KiB. No general REST request-body size limit is configured; recognized REST endpoints accept GET, plus HEAD for streaming/download.

`TestConcurrentAudioTransfersAreLimited` holds eight concurrent transfers and verifies an additional transfer receives HTTP 503. It failed before the cap was added and passes with the fix.

## 8. Errors, logs, and credential exposure

**Verdict: Credentials are not intentionally logged; network exposure is mitigated by the loopback default and deployment guidance.**

Authentication failures use generic client messages, and request URLs or parsed password/token fields are not logged. Some internal scanner/transcoder diagnostics can contain library paths; scanner errors redact the configured root and media diagnostics use library-relative paths. Tests verify malformed media does not reveal the absolute library location.

The Go server itself serves HTTP, and Subsonic clients can send credentials in query parameters. The default listener now binds to `127.0.0.1:4041`, verified by `TestDefaultListenAddressIsLoopback`. If `BOOKSONIC_ADDR` is explicitly set to a non-loopback address, put the server behind a trusted HTTPS proxy or private HTTPS service and ensure proxy logs do not record full request URIs. `DEPLOY.md` documents Tailscale Serve and Caddy options.

## 9. Docker and deployment

**Verdict: Go deployment is hardened; the legacy Java image remains out of scope.**

The Go `Dockerfile` runs as UID 10001, exposes port 4041, and does not bake in the credential key. `compose.go.yaml` binds the published port to host loopback, mounts the library read-only, and mounts the credential key as a read-only secret file. The legacy `install/docker/Dockerfile` still lacks a non-root user; it builds the separate legacy Java application and was not changed.

## 10. Dependencies (`govulncheck`)

**Verdict: No vulnerable dependencies reported with the selected Go toolchain.**

The Go module and Go Docker build select Go 1.27.4. The merged security branch's `govulncheck ./...` run reported no vulnerabilities; the Go 1.27.4 toolchain includes the fix for `GO-2026-6859`. Re-run `govulncheck ./...` when updating the Go toolchain or dependencies.

## Validation

The merged tree passed `go test ./...`, `go test -race ./...`, `go vet ./...`, and `go build ./cmd/booksonic` locally. The security-fix branch also recorded successful `govulncheck ./...` and `make apitest-new` runs before this merge. The loopback-default and concurrent-transfer regression tests passed after their fixes and failed before their respective fixes. GitHub Actions has not run on the merge commit.
