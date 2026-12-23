# Unrecommended

Unrecommended is a YouTube home page with no algorithm, like the Subscriptions page used to be, but without a Google account.

It keeps the channels you follow in a single SQLite file, and checks your channels for new videos when it starts and every 30 minutes after that.

You add each channel as Subscribed or Followed. Videos from a Subscribed channel stay on the home page until you've seen them. Videos from a Followed channel also leave the home page 15 days after they were published.

## Running it with Docker

On an x86-64 (amd64) machine, run the published image:

```sh
docker run -d --name unrecommended --restart unless-stopped --stop-timeout 70 \
  -p 8080:8080 -v unrecommended:/data ghcr.io/levriero/unrecommended:latest
```

Open <http://localhost:8080>. The database is kept in a volume called `unrecommended`.

For other processors, such as ARM, or to run your own changes, clone the repository and run:

```sh
docker compose up -d --build
```

The [Compose file](compose.yaml) keeps the database in a volume called `data`.

## Running it with Go

You'll need Go 1.27.3 or later. From a clone of the repository:

```sh
go run ./cmd/unrecommended
```

The app serves on port 8080 and keeps the SQLite database in `unrecommended.db`, in the directory you run the command from.

## Configuration

| Setting | What it does |
| --- | --- |
| `UNRECOMMENDED_ALLOWED_HOSTS` | Comma-separated host names to answer, such as `unrecommended.lan`. The app always answers `localhost`, names ending in `.localhost` and IP addresses. |
| `-dev` | Runs a development copy on port 8081 with `unrecommended-dev.db`. See [CONTRIBUTING.md](CONTRIBUTING.md). |
| `-healthcheck` | Exits with status 1 unless the copy running on this machine answers its home page. |

## Working on it

See [CONTRIBUTING.md](CONTRIBUTING.md) for the development copy and how to run the tests.
