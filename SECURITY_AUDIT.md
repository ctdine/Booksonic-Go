# Security Audit

**Scope:** Security review and remediation status for the Go audiobook server. The separate legacy Java Airsonic application is distinguished from the Go service where relevant.

## Summary of findings

| # | Severity | File | Lines | Vulnerability | Confidence | Status |
|---|----------|------|-------|---------------|------------|--------|
| 1 | 🟠 HIGH | `cmd/booksonic/main.go`; `internal/server/rest.go` | 77-92; 167-172 | Credentials and reusable tokens could be sent over cleartext HTTP by default | 9/10 | Fixed: default listener is loopback |
| 2 | 🟡 MEDIUM | `internal/server/rest.go`; `internal/server/transcode.go` | 34, 130-145, 546-561; 20 | No global concurrent stream/transcode cap; resource exhaustion is possible | 7/10 | Fixed: eight concurrent audio transfers maximum |
| 3 | ⚪ LOW | `install/docker/Dockerfile` | 1-3, 25-37 | Legacy Java image does not declare a non-root user; this is not a Go-server image | 8/10 | Not changed |

## Findings

### 1. Credentials are sent over cleartext HTTP by default

**Severity:** High  
**Files:** `cmd/booksonic/main.go:77-92`; `internal/server/rest.go:167-172`  
**Confidence:** 9/10  
**Status:** Fixed. The default listener now binds to `127.0.0.1:4041`, verified by `TestDefaultListenAddressIsLoopback`. An operator can explicitly set `BOOKSONIC_ADDR` to a non-loopback address; such exposure must remain behind a trusted HTTPS reverse proxy because the Go server itself serves HTTP only.
**Abuse before fix:** The default listener address was `:4041` (all interfaces) and the server used `ListenAndServe`, not TLS. REST credentials, including the plain password (`p`) or token and salt (`t`/`s`), are read from URL query parameters. If exposed to an untrusted network without a TLS-terminating proxy, an on-path attacker could capture passwords or reusable tokens and take over an account.
**Suggested fix:** Prefer the loopback default and require HTTPS for network access. Ensure proxies do not log credential-bearing query strings; move credentials out of URLs where client compatibility allows.

### 2. Unbounded concurrent requests can exhaust server resources

**Severity:** Medium  
**Files:** `internal/server/rest.go:29-39,130-145,546-561`; `internal/server/transcode.go:20`
**Confidence:** 7/10  
**Status:** Fixed. `RESTHandler` limits the process to eight concurrent audio streams/downloads; further requests receive HTTP 503 until a slot is available. `TestConcurrentAudioTransfersAreLimited` exercises the full-limit behavior. The cap is global to the handler/process and is not configurable or per-user.
**Abuse before fix:** The HTTP server had header and idle timeouts, but no global request or concurrent stream/transcode cap. A client able to authenticate (or otherwise make requests) could open many raw streams or transcodes concurrently, consuming file descriptors, CPU, memory, and subprocess capacity. A transcode can run for up to 12 hours; raw streams have no application-level duration cap.
**Suggested fix:** A global concurrency cap has been added. Consider per-user limits and reasonable duration/resource limits if the deployment threat model requires them.

### 3. Legacy Java Docker image runs without a declared non-root user

**Severity:** Low  
**File:** `install/docker/Dockerfile:1-3,25-37`  
**Confidence:** 8/10  
**Abuse:** The Dockerfile builds the legacy Java WAR and does not declare a non-root `USER`; absent an image-level user setting, the application runs as root. A compromise of that container could therefore have greater impact inside the container. This image is not the Go server's deployment image.  
**Suggested fix:** Set an unprivileged user in the image and ensure required directories and mounted volumes are accessible to it. Add a dedicated Go-server image/deployment configuration if Docker deployment of the Go server is intended.

## Checklist

### 1. Login: can any `/rest` endpoint be reached without logging in?

**Verdict:** No unauthenticated access to recognized endpoint handlers was found.  
Recognized endpoints authenticate before dispatch, including ping, media, and cover-art requests (`internal/server/rest.go:142-185`). Unknown endpoints return 404 (`internal/server/rest.go:231-247`). Missing and invalid credentials are covered by tests (`internal/server/rest_test.go:85-114`). Failed authentication returns HTTP 200 with an API-level failure response; this does not grant access to protected data or operations. The endpoints are network-reachable, and the cleartext transport risk is Finding 1.

### 2. Passwords: how are they stored? Where is the key kept?

**Verdict:** Passwords are encrypted, not one-way hashed; the key is supplied through the environment.  
AES-GCM uses a 32-byte key from `BOOKSONIC_CREDENTIAL_KEY`; the application does not write the key to a file (`cmd/booksonic/main.go:214-227`; `internal/auth/credentials.go:20-53`). Passwords are recoverable by design for Subsonic token authentication. The SQLite directory is created with mode `0700` and the database file is chmodded to `0600` (`internal/store/sqlite.go:30-39,105-109`). Setup documentation says to keep the key outside the repository (`docs/login-users.md:13-17`). Protect the deployment environment and backups containing the database.

### 3. File access: can any request read a file outside the library folder?

**Verdict:** No static remote traversal or absolute-path access was found; a local filesystem race remains a residual risk.  
Media access takes numeric item IDs rather than user-supplied paths (`internal/server/rest.go:539-552`). The scanner resolves the configured root, skips symlinks during traversal, and checks resolved paths remain inside the root (`internal/library/scanner.go:36-58,321-344,425-437`). Audio opens repeat the confinement check and require a regular file (`internal/library/scanner.go:113-160`). Tests cover traversal, absolute paths, and outside symlinks (`internal/server/download_test.go:64-89,91-132`; `internal/library/scanner_test.go:163-247`).  
**Residual risk:** Validation and `os.Open` are separate path-based operations. A local actor able to concurrently replace library directories or symlinks could race the checks. No remote path-injection route or evidence that an untrusted remote user can modify the library tree was found. For attacker-writable/shared libraries, use descriptor-relative opens with no-follow/confinement guarantees.

### 4. ffmpeg: can any user input reach the command line? Is there a timeout? Are processes cleaned up?

**Verdict:** No shell-command injection was found; a timeout and process wait are present.  
Transcoding options are parsed and constrained to supported formats and capped bitrates. Arguments go directly to `exec.CommandContext`, not through a shell, and audio is supplied on stdin (`internal/server/transcode.go:28-99`). The command context has a 12-hour timeout and derives from the request context; the process is waited for on handled completion paths (`internal/server/transcode.go:20,81-135`). FFmpeg stderr buffering is capped at 4 KB (`internal/server/transcode.go:138-157`). FFmpeg is not sandboxed and processes media with the server's OS privileges; keep it patched and treat library files as untrusted when other parties can supply them.

### 5. Database: is any SQL built from text?

**Verdict:** User values are parameterized; no SQL injection finding.  
Queries use placeholders for user-supplied values, including username lookups, bookmarks, IDs, and search patterns (`internal/store/sqlite.go:124-145`; `internal/store/bookmarks.go:14-50`; `internal/store/library.go:190-266`). Concatenated SQL fragments in library queries are fixed query text and column lists, not user-supplied SQL.

### 6. Web page (if present): CSRF, cookies, admin checks, XSS

**Verdict:** No web UI or HTML templates are present in the Go service; no current cookie-based CSRF or HTML XSS path was found.  
REST responses are encoded as JSON or XML (`internal/server/rest.go:711-731`). No cookie/session authentication or CSRF token mechanism was found; REST requests authenticate independently. `startScan` checks `user.Admin` (`internal/server/rest.go:210-223`). State-changing bookmark and scan operations use GET endpoints (`internal/server/rest.go:148-155,204-223,616-667`); because the Go service has no ambient cookie credentials, no cross-site request bypass of authentication was found. Use POST for state-changing operations if browser or cookie authentication is introduced. The separate legacy Java UI is outside this Go-service review.

### 7. Limits: request size, login attempts, number of streams

**Verdict:** Login attempts are throttled and concurrent audio transfers are capped globally at eight (Finding 2); no global request-size limit was found.
Login attempts are limited to five failures per client-address/username key for one minute, with an in-memory cap of 4,096 attempt entries (`internal/auth/login.go:51-55,69-120`). The HTTP server sets a five-second header timeout and a 60-second idle timeout (`cmd/booksonic/main.go:81-86`). The handler limits active audio streams/downloads to eight per process and returns HTTP 503 above capacity. Transcoding can run up to 12 hours; raw streams have no application-level duration cap. The login throttle is per source address and can be distributed across addresses.

### 8. Errors and logs: do they leak passwords, tokens or file paths?

**Verdict:** No credential logging was identified; logs may contain filesystem paths or media/transcoder diagnostics.  
The application does not log request URLs or parsed password/token fields. Authentication failures use generic messages (`internal/server/rest.go:167-183`); internal errors are logged server-side while clients receive generic error text (`internal/server/rest.go:706-709`). Scanner and FFmpeg logs can include filesystem paths or diagnostics (`internal/library/scanner.go:371-374`; `internal/server/transcode.go:112-135`). No credentials were identified in those log statements. The cleartext-HTTP exposure of credentials is Finding 1.

### 9. Docker: non-root user, read-only library, no extra ports, no secrets in the image

**Verdict:** No Go-specific Docker deployment was found; the checked-in Docker artifacts deploy the legacy Java app.  
`install/docker/Dockerfile:1,25` builds the legacy Java WAR, uses `alpine:3.11`, and does not declare a non-root `USER` (`install/docker/Dockerfile:1-3,25-37`); see Finding 3. `compose.yaml:1-12` runs the legacy Booksonic Air image, binds port 4040 to loopback, and mounts the library read-only. No application secret is declared there. Since these are not Go-server deployment artifacts, the Go server's container user, library mount mode, port exposure, and image secret handling cannot be assessed from this repository's Go deployment configuration.

### 10. Dependencies: `govulncheck`

**Verdict:** Scan completed; no vulnerable required modules were reported, but standard-library advisories were reported for the review environment's Go toolchain.  
`govulncheck` was not on `PATH`. Ran `go run golang.org/x/vuln/cmd/govulncheck@latest -show verbose ./...` without changing dependency manifests. It scanned the installed Go `go1.27.3` standard library and `github.com/mattn/go-sqlite3@v1.14.24`. Result: **0 vulnerabilities in required modules**, **3 symbol results**, and **4 package-only results**:

**Symbol results**

- `GO-2026-7052` — excessive CPU usage in `ReverseProxy` when forwarding many trailers; fixed in Go `1.27.5`.
- `GO-2026-7038` — excessive memory consumption from unused JSON errors in decoding; fixed in Go `1.27.5`.
- `GO-2026-6859` — HTTP/1 server crash involving a `MaxBytesReader` header race; fixed in Go `1.27.4`.

**Package-only results not called by the code according to the scan**

- `GO-2026-7051` — excessive CPU consumption in IDNA processing; fixed in Go `1.27.5`.
- `GO-2026-7049` — HTTPS proxy HTTP/2 connection pooled under target authority; fixed in Go `1.27.5`.
- `GO-2026-7039` — memory pinning from small multipart field names and large `Content-Disposition` headers; fixed in Go `1.27.5`.
- `GO-2026-7037` — excessive allocations in media-type parsing; fixed in Go `1.27.5`.

The advisories are in the standard library, not the required third-party module. The production Go toolchain was not available to verify, so these results apply to the review environment's `go1.27.3`; upgrade the production toolchain to a patched release and rerun the scan.

## Verification

- `TestDefaultListenAddressIsLoopback` and `TestConcurrentAudioTransfersAreLimited` both passed after their fixes; each failed before its corresponding fix.
- `go test -race ./...`, `go vet ./...`, and `go build ./cmd/booksonic` passed locally.
- GitHub Actions has not run on these commits because they have not been pushed.
