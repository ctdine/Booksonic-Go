# Scope

## Features to rebuild

- Connect and log in using the Ultrasonic phone app.
- Support at least two users, with separate listening progress.
- Browse audiobooks using the existing author/book folder structure, without
  rearranging the library for another application.
- Read the audiobook library from an SMB share, which can be mounted on the
  host and made available to the server as a library folder.
- Scan and search the library.
- Play audiobooks and resume where each user left off.
- Display cover art.
- Download (offline listening): download books to listen offline in the client.
- Provide a minimal administration web page to manage users and library
  folder locations; a full listening web interface is not required.
- Work behind the existing Cloudflare address and Nginx Proxy Manager setup,
  so users can connect from outside the home.
- Optionally find cover art online.
- List audio files that could not be read during a scan, so they can be replaced.

## Existing data

No import of old accounts, listening progress, or other server data is
required. The library can be rescanned.

## Out of scope

Everything not listed above.
