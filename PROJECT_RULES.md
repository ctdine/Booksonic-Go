# Project rules

- Language: Go. Database: SQLite. One Docker container.
- Never change a test to make it pass. Ask me first.
- Never build shell commands from text. Pass arguments as a list.
- All audiobook file access must stay inside the library folder. The database
  and server settings may use a separate writable data folder.
- Never store passwords as plain text.
- Only build features listed in SCOPE.md.
- Small changes. One commit per change.
- Licence: GPLv3, same as the original.

These rules apply to the new server. The old server is used only as a local
reference for comparison; it is not the new implementation.
