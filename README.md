# Unrecommended

Unrecommended is a YouTube home page with no algorithm, like the Subscriptions page used to be, but without a Google account.

It keeps the channels you follow in a single SQLite file, and checks your channels for new videos when it starts and every 30 minutes after that.

## Running it with Docker

```yaml
services:
  unrecommended:
    build: https://github.com/levriero/unrecommended.git
    ports:
      - "8080:8080"
    volumes:
      - data:/data
    stop_grace_period: 70s
    restart: unless-stopped

volumes:
  data:
```

## Running it with Go

You'll need Go 1.27. From a clone of the repository:

```
go run ./cmd/unrecommended
```

The app serves on port 8080 and keeps the SQLite database in `unrecommended.db`, in the directory you run the command from.

## Working on it

`go run ./cmd/unrecommended -dev` starts a development copy on port 8081 with its own database: `unrecommended-dev.db`. Channels you add to it come with their existing videos still unseen, so you get a full home page to look at straight away.

Before you send a change read [CONVENTIONS.md](CONVENTIONS.md).
