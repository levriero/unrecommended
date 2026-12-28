# Unrecommended

Unrecommended shows new videos from the YouTube channels you choose, without recommendations or a Google account. It checks for uploads at startup and every 30 minutes.

## Run locally

From a clone of this repository, start the app with Docker Compose or Go, then open <http://localhost:8080>. Add a channel by its YouTube URL or `@handle`.

### Docker Compose

```sh
docker compose up -d --build
```

[Compose](compose.yaml) stores the SQLite database in the `data` volume.

### Go

Use the Go version specified in [go.mod](go.mod) or later.

```sh
go run ./cmd/unrecommended
```

The app stores its database in `unrecommended.db` in the working directory.

## Address and database

Set `UNRECOMMENDED_ADDR` to change the address the app listens on, for example `127.0.0.1:8080` to accept connections only from the same computer. The default is `:8080`, which accepts connections from the network.

Set `UNRECOMMENDED_DB` to change the database path.

Docker Compose doesn't use these settings. To change the address or port, edit `ports` in [compose.yaml](compose.yaml).

## Custom host names

The app accepts requests for IP addresses, `localhost` and names ending in `.localhost`. For other names, set `UNRECOMMENDED_ALLOWED_HOSTS` to a comma-separated list, for example `unrecommended.lan,tv.lan`. Leave out schemes, ports, paths and wildcards.

## Health check

`unrecommended -healthcheck` checks database access via the local `/healthz` endpoint. It exits with status 1 unless it receives HTTP 200.

## Licence

[GNU General Public License, version 3](LICENSE)
