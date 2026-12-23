# Secure deployment for the Go server

The Go server speaks HTTP by itself. Do not expose its port directly to the
internet: Subsonic clients can send passwords or login tokens in the URL.
Instead, use one of the HTTPS options below. Both options let the server keep
listening only on the computer running it.

## Start the Go server with Docker Compose

The [`compose.go.yaml`](./compose.go.yaml) file is for the Go server.

The container publishing workflow pushes `ghcr.io/ctdine/booksonic-go:latest`
on updates to `master`, along with a `sha-<commit>` tag. Docker-compatible
Git tags beginning with `v` also publish an image with that tag, without
changing `latest`. The image currently targets
`linux/amd64`. Package visibility is managed separately in GitHub Packages;
authenticate to GHCR before pulling if the package is private. The Compose
instructions below build locally instead of pulling the published image.

1. Install Docker Engine and the Docker Compose plugin.
2. Create a folder for the database and the key file:

   ```sh
   mkdir -p data-go secrets
   umask 077
   openssl rand -hex 32 > secrets/booksonic-credential-key
   chmod 600 secrets/booksonic-credential-key
   ```

3. Give the container's account (UID 10001) access to the data folder and key
   file. On a typical Linux computer, run:

   ```sh
   sudo chown 10001:10001 data-go secrets/booksonic-credential-key
   ```

   Keep the key file out of backups that contain the database, and do not send
   it to anyone. Losing or replacing the key makes saved passwords unreadable.
4. Set `BOOKSONIC_LIBRARY_PATH` to the full path of your audiobook folder, then
   build and start the Go server:

   ```sh
   export BOOKSONIC_LIBRARY_PATH=/full/path/to/audiobooks
   docker compose -f compose.go.yaml up -d --build
   ```

   The example publishes port 4041 on this computer's loopback interface only,
   runs as a non-root account, and mounts the audiobook folder read-only.
   The `data-go` folder must be writable by UID 10001.

5. Add the first administrator account. The password is read from the prompt
   and is not placed in the command line:

   ```sh
   read -r -s -p "Administrator password: " BOOKSONIC_USER_PASSWORD
   printf '\n'
   printf '%s\n' "$BOOKSONIC_USER_PASSWORD" |
     docker compose -f compose.go.yaml exec -T booksonic-go \
       booksonic user add --username admin --admin
   unset BOOKSONIC_USER_PASSWORD
   ```

   If `docker compose exec` says the service is not running, check its status
   with `docker compose -f compose.go.yaml ps` and its messages with
   `docker compose -f compose.go.yaml logs`.

## Private access with Tailscale

Use this option when only you or your team need access and your devices can
join the same Tailscale network (tailnet). Install and sign in to Tailscale on
the server computer, then run:

```sh
tailscale serve --bg 127.0.0.1:4041
```

Tailscale Serve provides HTTPS on the server's tailnet name and forwards
requests to the loopback-only Go service. Open the HTTPS address shown by
Tailscale from an authorized device. Do not publish port 4041 on your router.
Tailscale Serve is private to the tailnet; it is not a public website.

## Public access with Caddy

Use this option only if you need access from outside a private tailnet. Point a
domain name you control to the server and configure Caddy on the same computer.
Caddy obtains and renews the HTTPS certificate, then forwards requests to the
loopback-only Go service:

```caddyfile
booksonic.example.com {
    reverse_proxy 127.0.0.1:4041
    log {
        format filter {
            request>uri replace "[redacted]"
        }
    }
}
```

Replace `booksonic.example.com` with your domain. The log filter hides the
entire request address, including its query string, because Subsonic
credentials may be included there. If you change the logging format or send
logs to another service, make sure it does not record full request URLs.
The application does not provide TLS itself; Caddy must be the only public
route to it. Do not change the Compose port binding to `0.0.0.0`.

Use HTTPS even when clients support token login. Tokens and salts are still
credentials, and unencrypted HTTP lets anyone on the network observe them.
Keep the server's key file private and separate from database backups.

## Login limits behind a reverse proxy

Five wrong passwords lock that username out for a minute, but only for the
address they came from. Behind a reverse proxy every visitor seems to share
the proxy's address, so one visitor can lock out everyone using that username.
To prevent this, set `BOOKSONIC_TRUSTED_PROXIES` to a comma-separated list of
the proxy's IP addresses or CIDR ranges, for example:

```yaml
environment:
  BOOKSONIC_TRUSTED_PROXIES: "172.20.0.5"
```

Use the address that Booksonic sees, which for a proxy in Docker is usually
its container or Docker network gateway address. The server then reads the
visitor's address from `X-Forwarded-For`, which the proxy must add to rather
than pass through unchanged. It uses the last address in the header that is not
a trusted proxy. If Cloudflare is in front of the proxy, also list
[Cloudflare's address ranges](https://www.cloudflare.com/ips/); otherwise
visitors are identified by Cloudflare's addresses.

List only proxies you control or rely on, and make the proxy the only route in
from those addresses. Anyone who can connect from a trusted address can claim
to be any visitor. In particular, trusting a Docker gateway address may also
trust direct connections to a published port. An invalid value stops the server
at startup. When unset, `X-Forwarded-For` is ignored.

## Resource limits

Defaults are 8 active streams per account and 8 total, with at most 2
transcodes per account and 4 total. Transcodes stop after 8 hours, and request
headers are limited to 16 KiB. To change these limits, set the corresponding
`BOOKSONIC_MAX_STREAMS_PER_USER`, `BOOKSONIC_MAX_STREAMS_TOTAL`,
`BOOKSONIC_MAX_TRANSCODES_PER_USER`, `BOOKSONIC_MAX_TRANSCODES_TOTAL`,
`BOOKSONIC_MAX_HEADER_BYTES`, or `BOOKSONIC_TRANSCODE_TIMEOUT` environment
setting in the Compose file. Invalid values stop the server at startup.
