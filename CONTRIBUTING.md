# Contributing

## Trying out a change

`go run ./cmd/unrecommended -dev` starts a development copy on port 8081 with its own database: `unrecommended-dev.db`. Any channels you add to it will come with their videos unseen, so you get a full home page to look at straight away.

If you want to start from an empty database without touching the one you already have, build the binary and run it with `-dev` from a fresh directory.

## Before sending a change

```sh
gofmt -l .
go vet ./...
go fix -diff ./...
go test -race ./...
```

The tests use mocked responses captured from YouTube. The browser tests are skipped if you don't have Chrome or you run with `-short`.

## A few things worth knowing

You can use the app with JavaScript turned off. If you're adding a bit of JavaScript to a form, the [dismiss button](internal/web/static/dismiss.js) is a good example. There's no separate frontend build.

Ideally, any upgrade should work with the database someone already has. If you need to change the schema, add a migration rather than editing one that's been released.
