# Unrecommended

Unrecommended shows new videos from the YouTube channels you choose, without recommendations or a Google account. It checks for uploads at startup and every 30 minutes.

## Run locally

From a clone of this repository, start the app with Docker Compose or Go, then open <http://localhost:8080>. [Choose a password](#sign-in), then add a channel by its YouTube URL or `@handle`.

### Docker Compose

```sh
docker compose up -d --build
```

Compose stores the SQLite database in the `data` volume. To change the listening address or port, edit `ports` in [compose.yaml](compose.yaml).

### Go

Use the Go version specified in [go.mod](go.mod) or later.

```sh
go run ./cmd/unrecommended
```

`UNRECOMMENDED_ADDR` sets the listening address. It defaults to `127.0.0.1:8080`.

`UNRECOMMENDED_DB` sets the database path. It defaults to `unrecommended.db` in the working directory.

## Sign in

Until you choose a password, the app writes a setup code to its log each time it starts. Only the latest code works. With Docker Compose, find it with `docker compose logs unrecommended`.

Open the app, then enter the code and a password of at least 15 characters. Each device stays signed in until you sign out or don't use the app on it for 90 days.

### Forgotten password

Reset the password with the command for your setup. The Docker Compose command needs the app to be running. The Go command works either way.

```sh
docker compose exec unrecommended /usr/local/bin/unrecommended -reset-password
```

```sh
go run ./cmd/unrecommended -reset-password
```

With Go, use the same working directory and `UNRECOMMENDED_DB` as the app. The command signs out every device and prints a setup code for choosing a new password. Your channels and history stay as they are.

### HTTPS

You can sign in at `http://localhost` on the computer that runs the app. From other devices you need HTTPS, because anyone on the network could read a password sent over HTTP.

Put a reverse proxy with an HTTPS certificate in front of the app. It must pass on the `Sec-Fetch-Site` and `Origin` request headers, as proxies do by default. If you use a host name, [allow it](#custom-host-names).

## Custom host names

The app accepts requests for IP addresses, `localhost` and names ending in `.localhost`. For other names, set `UNRECOMMENDED_ALLOWED_HOSTS` to a comma-separated list, for example `unrecommended.lan,tv.lan`. Leave out schemes, ports, paths and wildcards.

## Health check

`unrecommended -healthcheck` checks database access via the local `/healthz` endpoint. It exits with status 1 unless it receives HTTP 200.

## Licence

[GNU General Public License, version 3](LICENSE)
