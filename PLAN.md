# Booksonic-Go plan

Follow [PROJECT_RULES.md](PROJECT_RULES.md) and build only the features in
[SCOPE.md](SCOPE.md). Make small changes and commit each one.

## Current status

- The old Booksonic-Air server and fake audiobook library are set up for
  comparison. API tests exist in `apitests`.
- The new Go server supports Subsonic password/token login, SQLite-backed
  users, encrypted credentials, and failed-login limits. Use the command-line
  user commands to add, list, and remove accounts.
- Go unit tests, build checks, and the focused new-server authentication API
  test have passed locally. GitHub Actions also runs CodeQL analysis. The
  library, playback, bookmarks, and web administration features are not
  implemented yet.
- The two-user bookmark isolation test is deferred until library browsing and
  bookmarks are implemented. Do not edit API tests without asking first.

## Next steps

1. Implement folder-based library scanning, browsing, and search, including
   libraries mounted from SMB shares. Keep audiobook access inside the library.
2. Implement playback, seeking, downloads, cover art, and per-user bookmarks;
   then run the deferred two-user isolation test.
3. Add minimal user and library web administration and verify access behind
   the existing Cloudflare and Nginx Proxy Manager setup.
4. Consider the optional online cover-art feature. Check the remaining scope
   against tests and document any gaps.

Do not expose the old test server publicly or use it with real data.
