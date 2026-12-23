# Contributing

## Trying out a change

`go run ./cmd/unrecommended -dev` starts a development copy on port 8081 with its own database: `unrecommended-dev.db`. Any channels you add to it will come with their videos unseen, so you get a full home page to look at straight away.

If you want to start from an empty database without touching the one you already have, build the binary and run it with `-dev` from a fresh directory.

## Before sending a change

Install the tools with [mise](https://mise.jdx.dev) by running `mise install`, then run `mise exec -- just check`, or `just check` if your shell activates mise. The tests use mocked responses captured from YouTube. `just check` needs Chrome for the browser tests. `go test` skips them if you don't have Chrome or you run with `-short`.

## A few things worth knowing

You can use the app with JavaScript turned off. If you're adding a bit of JavaScript to a form, the Mark seen button in [app.js](internal/web/static/app.js) is a good example. There's no separate frontend build.

Ideally, any upgrade should work with the database someone already has. If you need to change the schema, add a migration rather than editing one that's been released.
