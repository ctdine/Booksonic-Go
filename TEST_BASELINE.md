# Old server test baseline

This repository already contains the old Booksonic-Air source. The Compose
setup runs the old server in a container, not the future Go server. It uses
only the fake books in `testdata/library` and stores its own disposable
settings in `testdata/air-config`. It does not mount your real library or
old server data.

1. Install and start [Docker Desktop for Mac](https://docs.docker.com/desktop/setup/install/mac-install/).
2. In a terminal opened in this repository, run `docker compose up`.
3. Open http://localhost:4040. The image's initial login is `admin` / `admin`.
   Change that password after logging in. The test server listens only on this
   Mac; do not connect it to your public proxy.
4. The default media folder is `/music`, which is the test library. If the
   books do not appear immediately, start a media folder scan in the server's
   settings and wait for it to finish. Browse the folder tree to see the three
   books.
5. To stop the server, press Ctrl+C in the terminal.

The test configuration folder is ignored by Git because it can contain
passwords and other local settings. The test audio is silent and contains no
real audiobook content.

The old server image is [deprecated](https://docs.linuxserver.io/deprecated_images/docker-booksonic-air/)
and no longer receives updates. Its `latest` tag is unavailable, so the setup
uses a specific older release. It is for local comparison only.
