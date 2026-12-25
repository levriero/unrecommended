# Contributing

Run `mise install` with [mise](https://mise.jdx.dev) to install the development tools. Install Chrome for the browser tests.

## Try a change

```sh
go run ./cmd/unrecommended -dev
```

Open <http://localhost:8081>. The development server uses `unrecommended-dev.db` and marks all videos in a newly added channel’s feed as unseen.

Keep forms usable without JavaScript. See the Mark seen button in [app.js](internal/web/static/app.js).

For schema changes, add a migration. Leave released migrations intact.

## Before submitting

Run `mise exec -- just check`. Tests use recorded YouTube responses. For a quicker run without browser tests, use `go test -short ./...`.
