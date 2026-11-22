# Unrecommended

Unrecommended is a YouTube home page with no algorithm, like the Subscriptions page used to be, but without a Google account.

It keeps the channels you follow in a single SQLite file, and checks your channels for new videos when it starts and every 30 minutes after that.

## Running it with Docker

Clone the repository and run:

```sh
docker compose up -d --build
```

Open <http://localhost:8080>. The [Compose file](compose.yaml) keeps the database in a volume called `data`.

## Running it with Go

You'll need Go 1.27.3 or later. From a clone of the repository:

```sh
go run ./cmd/unrecommended
```

The app serves on port 8080 and keeps the SQLite database in `unrecommended.db`, in the directory you run the command from.

## Using your own hostname

If you want to open the app at a name like `unrecommended.lan`, set `UNRECOMMENDED_ALLOWED_HOSTS` before starting it. Separate multiple names with commas. You don't need to set this for `localhost` or an IP address.

## Working on it

See [CONTRIBUTING.md](CONTRIBUTING.md) for the development copy and how to run the tests.
