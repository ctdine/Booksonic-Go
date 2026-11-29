# Go Audiobook Server Security Audit

**Audit date:** 2026-11-29  
**Scope:** Go server under `cmd/booksonic` and `internal/`. The repository also contains a separate, legacy Java/Airsonic application; Docker findings are scoped accordingly.  
**Validation:** `go test ./...` passed. `go run golang.org/x/vuln/cmd/govulncheck@latest ./...` reported one standard-library vulnerability (item 10).

## 1. Login and REST authentication

**Verdict: PASS — all recognized REST endpoints require authentication.**

`RESTHandler.ServeHTTP` resolves only recognized `/rest/` endpoints, then authenticates before dispatching any of them, including `ping` and media endpoints ([internal/server/rest.go](internal/server/rest.go#L142), [internal/server/rest.go](internal/server/rest.go#L168), [internal/server/rest.go](internal/server/rest.go#L231)). Requests to unknown endpoint names return 404 rather than exposing a REST operation. `startScan` additionally checks the authenticated user’s administrator flag.

The REST protocol accepts credentials or tokens in query parameters; their transport and logging exposure is covered in item 8.

## 2. Password storage and encryption key

**Verdict: FINDING**

- **Medium — Reversible password storage; encryption key is supplied through the process environment.** Passwords are encrypted with AES-GCM (random nonce, username as associated data) and stored as ciphertext in SQLite, rather than stored as a one-way password hash ([internal/auth/credentials.go](internal/auth/credentials.go#L10), [internal/auth/credentials.go](internal/auth/credentials.go#L35), [internal/store/sqlite.go](internal/store/sqlite.go#L121)). This is needed by the current Subsonic token flow, which computes a token from the original password. The 32-byte key is read from `BOOKSONIC_CREDENTIAL_KEY` as hex ([cmd/booksonic/main.go](cmd/booksonic/main.go#L232)). A database-only theft does not immediately reveal passwords, but compromise of both the database and runtime environment/process can recover every password.
  - **Suggested fix:** Supply the key through a dedicated secret manager or protected secret mount, restrict process/environment inspection, and keep it separate from database backups. Document key backup and rotation. If protocol compatibility permits, prefer a design that does not require recoverable passwords.

## 3. File access outside the library

**Verdict: PASS for direct request-controlled paths; LOW-severity residual race finding.**

REST media access takes a numeric catalog ID, not a user-supplied path ([internal/server/rest.go](internal/server/rest.go#L539)). `resolveInside` resolves symlinks and rejects targets outside the canonical library root; the scanner also skips symlink entries ([internal/library/scanner.go](internal/library/scanner.go#L113), [internal/library/scanner.go](internal/library/scanner.go#L328), [internal/library/scanner.go](internal/library/scanner.go#L425)). Existing tests exercise `../`, an absolute path, and an external symlink and verify that outside file contents are not returned ([internal/server/download_test.go](internal/server/download_test.go#L68), [internal/server/download_test.go](internal/server/download_test.go#L90), [internal/library/scanner_test.go](internal/library/scanner_test.go#L193)).

- **Low — TOCTOU window between symlink validation and file open.** `OpenAudioFile` resolves and checks a path, then separately stats and opens it by pathname ([internal/library/scanner.go](internal/library/scanner.go#L124), [internal/library/scanner.go](internal/library/scanner.go#L131), [internal/library/scanner.go](internal/library/scanner.go#L144)). A local actor able to rename library entries concurrently could race those operations and replace a checked path component with a symlink to an outside file.
  - **Suggested fix:** Open files relative to an already-open library-root directory using a traversal-resistant API (for example, `os.Root` where available or equivalent `openat`/`openat2` handling), and validate the opened descriptor rather than re-opening a checked pathname.

## 4. ffmpeg and command execution

**Verdict: PASS — no request-to-shell injection found; timeout and process cleanup are present.**

The only command is `ffmpeg` invoked directly with `exec.CommandContext`, not through a shell. Format is allow-listed, bitrate and offset are parsed as integers, and media is supplied on stdin; request text is not interpolated into an executable or arbitrary option ([internal/server/transcode.go](internal/server/transcode.go#L28), [internal/server/transcode.go](internal/server/transcode.go#L81), [internal/server/transcode.go](internal/server/transcode.go#L98)). The context has a 12-hour timeout and inherits request cancellation; the handler cancels on output failure/HEAD and waits for the child process. Tests cover stopping the process after client disconnect ([internal/server/transcode_test.go](internal/server/transcode_test.go#L48)).

The timeout is unusually long and concurrency is not bounded; those resource risks are reported in item 7.

## 5. SQL construction

**Verdict: PASS — no SQL injection path found.**

SQL statements use placeholders for user-, request-, and library-derived values throughout the user, bookmark, and library stores ([internal/store/sqlite.go](internal/store/sqlite.go#L121), [internal/store/bookmarks.go](internal/store/bookmarks.go#L14), [internal/store/library.go](internal/store/library.go#L176)). The few concatenated fragments are fixed column lists or fixed SQL text; search input is escaped for `LIKE` and still passed as a bound parameter ([internal/store/library.go](internal/store/library.go#L194), [internal/store/library.go](internal/store/library.go#L238)).

## 6. Web page: CSRF, cookies, administrator checks, and XSS

**Verdict: PASS — no direct web-page finding identified.**

The admin UI issues a random CSRF token per server-side session and checks it on every POST, including login; session IDs are random, HttpOnly, SameSite=Strict, and use Secure when the request appears HTTPS/non-local ([internal/server/admin.go](internal/server/admin.go#L119), [internal/server/admin.go](internal/server/admin.go#L384), [internal/server/admin.go](internal/server/admin.go#L399)). Each authenticated request reloads the account and checks both administrator status and the credential version ([internal/server/admin.go](internal/server/admin.go#L137)). The templates use Go `html/template`, which escapes interpolated values, and responses set a restrictive CSP ([internal/server/admin.go](internal/server/admin.go#L85), [internal/server/admin.go](internal/server/admin.go#L295), [internal/server/admin.html](internal/server/admin.html#L1)).

The REST API has GET operations that modify bookmarks/start scans, but REST authentication is query-credential based rather than ambient browser-cookie authentication; no unauthenticated cookie-based CSRF path was found. Query credential exposure is addressed in item 8.

## 7. Request, login, and stream limits

**Verdict: FINDINGS**

- **Medium — Login-attempt state can be exhausted by unauthenticated clients.** There are five failures per client/username for a minute and a global cap of 4,096 attempt keys ([internal/auth/login.go](internal/auth/login.go#L54), [internal/auth/login.go](internal/auth/login.go#L71), [internal/auth/login.go](internal/auth/login.go#L86)). An attacker can submit failures for many distinct, arbitrarily long usernames until the global map fills; new keys (including legitimate logins) are then rate-limited until entries expire. The request URI is subject to Go’s default header limit, but the application does not impose a username-length limit on REST authentication.
  - **Suggested fix:** Bound username/query lengths before authentication and use a rate limiter that cannot be globally exhausted by attacker-chosen keys; consider per-IP and global controls with safe proxy handling.
- **Medium — No concurrent-stream/transcoder limit and no short request deadline.** Every authenticated user can start another transfer, and transcodes may run for up to 12 hours ([internal/server/rest.go](internal/server/rest.go#L539), [internal/server/transcode.go](internal/server/transcode.go#L20)). Many concurrent or intentionally slow streams can consume file descriptors, CPU, bandwidth, and process slots. The HTTP server configures read-header and idle timeouts but not an overall read/write timeout or an explicit header-size limit ([cmd/booksonic/main.go](cmd/booksonic/main.go#L101)).
  - **Suggested fix:** Cap concurrent streams/transcodes globally and per user, apply suitable deadlines and request/header limits, and choose a transcode timeout appropriate to expected audiobook length.

Admin POST bodies are capped at 8 KiB ([internal/server/admin.go](internal/server/admin.go#L119)); REST handlers accept GET, plus HEAD for streaming/download. Search result counts are capped at 500 ([internal/server/rest.go](internal/server/rest.go#L468)).

## 8. Errors, logs, and credential exposure

**Verdict: FINDINGS**

- **Medium — REST passwords/tokens travel in query strings over plain HTTP.** Authentication reads `u`, `p`, `t`, and `s` from the URL query ([internal/server/rest.go](internal/server/rest.go#L168)); the server starts with `ListenAndServe` and does not configure TLS ([cmd/booksonic/main.go](cmd/booksonic/main.go#L110)). Network observers can capture credentials, and reverse-proxy/access logs commonly record request targets (including query strings). The Go application itself does not install an HTTP access logger, but that does not protect the network or an upstream proxy.
  - **Suggested fix:** Require TLS at the server or a trusted reverse proxy, ensure access logs redact query credentials, and avoid sending password parameters where clients support token authentication.
- **Low — Internal error logs can include absolute library paths.** Scanner errors wrap paths and log them, while the HTTP response is generic ([internal/library/scanner.go](internal/library/scanner.go#L129), [internal/library/scanner.go](internal/library/scanner.go#L323), [internal/server/rest.go](internal/server/rest.go#L706)). A person with log access can learn host filesystem layout; no password or token logging was found in the application’s log calls.
  - **Suggested fix:** Restrict log access and redact absolute paths from errors that may contain library filenames.

## 9. Docker and deployment

**Verdict: FINDING — Go image absent; checked deployment artifacts are mixed/legacy.**

- **Medium — The available Dockerfile runs as root by default and declares extra legacy ports.** `install/docker/Dockerfile` starts from Alpine 3.11, has no `USER` directive, and declares the application port plus UPnP and UDP 1900 ([install/docker/Dockerfile](install/docker/Dockerfile#L1), [install/docker/Dockerfile](install/docker/Dockerfile#L27), [install/docker/Dockerfile](install/docker/Dockerfile#L30), [install/docker/Dockerfile](install/docker/Dockerfile#L31)). If this legacy Java/Airsonic image is built/run, it is not least-privilege; `EXPOSE` is metadata (ports are not automatically published), but `docker run -P` can publish them. This Dockerfile does not build the Go server.
  - **Suggested fix:** For the Go service, provide a maintained minimal image that uses a non-root UID and only necessary ports. For the legacy image, use a supported base, add a non-root user, and remove unused exposed ports.

The checked `compose.yaml` uses an external LinuxServer Booksonic Air image rather than the Go binary, binds its port to loopback, and mounts the library read-only ([compose.yaml](compose.yaml#L4), [compose.yaml](compose.yaml#L9), [compose.yaml](compose.yaml#L12)). No credential key or other secret is copied into the inspected Dockerfile or Compose configuration. No Go-specific Docker image exists in the checked paths.

## 10. Dependencies (`govulncheck`)

**Verdict: FINDING — one standard-library vulnerability reported.**

Command run: `go run golang.org/x/vuln/cmd/govulncheck@latest ./...`

- **Medium — GO-2026-6859: HTTP/1 server crash due to a `MaxBytesReader` header race.** The scan reported the audit environment’s standard library as `net/http@go1.27.3`, fixed in `go1.27.4`, and produced call traces into the server’s HTTP handling (including admin form parsing at [internal/server/admin.go](internal/server/admin.go#L119)). `govulncheck` found no other vulnerabilities in imported packages or required modules. The command exited nonzero because of this finding.
  - **Suggested fix:** Build and run with a Go toolchain containing the fix (Go 1.27.4 or later patched release), and rerun `govulncheck` against the actual production build toolchain. `go.mod` declares `go 1.21`, so the production toolchain must be checked separately; this result identifies the toolchain used for this audit.

## Overall

The REST authentication checks, SQL parameterization, direct path-traversal defenses, ffmpeg argument handling, and admin-page protections look sound in the reviewed Go code. Prioritize patching the reported Go standard-library issue, TLS/query-secret handling, and resource exhaustion controls. The audit did not modify application code.
