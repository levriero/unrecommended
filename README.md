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

Until you choose a password, the app logs a new setup code each time it starts. Only the latest code works. With Docker Compose, run `docker compose logs unrecommended` to find it.

Open the app, enter the code and choose a password of at least 15 characters. The app signs you out on each device after 90 days of inactivity.

### Forgotten password

Resetting the password signs out all devices and prints a new setup code. It keeps your channels and history.

With Docker Compose, run this while the app is running:

```sh
docker compose exec unrecommended /usr/local/bin/unrecommended -reset-password
```

With Go, use the app's working directory and `UNRECOMMENDED_DB` setting. If the app is stopped, use the new code in its log when you start it again.

```sh
go run ./cmd/unrecommended -reset-password
```

### HTTPS

On the computer that runs the app, you can sign in at `http://localhost`. Other devices need HTTPS to keep your password private on the network.

Set up a reverse proxy with an HTTPS certificate. Make sure it forwards the `Sec-Fetch-Site` and `Origin` headers. If you use a host name, [allow it](#custom-host-names).

## Custom host names

The app accepts requests for IP addresses, `localhost` and names ending in `.localhost`. For other names, set `UNRECOMMENDED_ALLOWED_HOSTS` to a comma-separated list, for example `unrecommended.lan,tv.lan`. Leave out schemes, ports, paths and wildcards.

## Health check

`unrecommended -healthcheck` checks database access via the local `/healthz` endpoint. It exits with status 1 unless it receives HTTP 200.

## Licence

[GNU General Public License, version 3](LICENSE)
