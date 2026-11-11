# Conventions

We follow [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments), [Go Test Comments](https://go.dev/wiki/TestComments) and [Go Doc Comments](https://go.dev/doc/comment), and the server layout from [Organizing a Go module](https://go.dev/doc/modules/layout).

## Before you commit

Run these and make sure they pass:

```
gofmt -l .
go vet ./...
go fix -diff ./...
go test -race ./...
```

`gofmt -l` and `go fix -diff` should print nothing. If they do, `gofmt -w .` and `go fix ./...` apply the changes.

Commit messages follow the [Go project's style](https://go.dev/doc/contribute#commit_messages).

## Tests

Tests don't touch the network. YouTube doesn't document the feeds and pages we read so the tests run against responses captured from YouTube instead.

For anything that depends on time, use `testing/synctest` so the code under test doesn't need a clock parameter just for tests.

The browser tests in `internal/web` drive headless Chrome with chromedp. They need Chrome installed and are skipped without it, or with `-short`.
