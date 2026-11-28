# Booksonic-Go plan

Follow [PROJECT_RULES.md](PROJECT_RULES.md) and build only the features in
[SCOPE.md](SCOPE.md). Make small changes and commit each one.

## Current status

- The old Booksonic-Air server and fake audiobook library are set up for
  comparison. API tests exist in `apitests`.
- Password encryption, login verification, and failed-login limits have unit
  tests. They are not yet connected to a running Go server or a database.
- The two-user bookmark isolation test is deferred until library browsing and
  bookmarks are implemented. Do not edit API tests without asking first.

## Next steps

1. Resolve tool approvals needed to continue. Build the minimum Go server
   foundation, SQLite user storage in a separate writable data folder, and
   the login and users feature. Keep passwords encrypted and supply the
   encryption key through an environment variable.
2. Connect login to the Subsonic API, add a command to run the relevant API
   tests against the new server, and verify login against both server
   implementations. Set up and verify the requested build and security checks.
3. Implement folder-based library scanning, browsing, and search, including
   libraries mounted from SMB shares. Keep audiobook access inside the library.
4. Implement playback, seeking, downloads, cover art, and per-user bookmarks;
   then run the deferred two-user isolation test.
5. Add minimal user and library administration and verify access behind the
   existing Cloudflare and Nginx Proxy Manager setup.
6. Consider the optional online cover-art feature. Check the remaining scope
   against tests and document any gaps.

Do not expose the old test server publicly or use it with real data.
