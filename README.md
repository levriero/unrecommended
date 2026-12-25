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

## Custom host names

The app accepts requests for IP addresses, `localhost` and names ending in `.localhost`. For other names, set `UNRECOMMENDED_ALLOWED_HOSTS` to a comma-separated list, for example `unrecommended.lan,tv.lan`. Leave out schemes, ports, paths and wildcards.

## Health check

`unrecommended -healthcheck` exits with status 1 unless the local server’s `/healthz` returns HTTP 200, which means that it can read its database.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for development and testing.

## Licence

[GNU General Public License, version 3](LICENSE)
