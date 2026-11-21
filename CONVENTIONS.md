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

## Frontend

- **HTML first.** Render pages with Go's `html/template` and style them with plain CSS. Use native links for navigation and native forms for changes. An app task must work without JavaScript; a successful native POST redirects to a GET. Third-party embeds may need JavaScript, so keep a plain link to the content.
- **Enhance specific interactions, not whole pages by default.** Start with plain browser JavaScript. Keep scripts in `internal/web/static`, load them without blocking rendering, and use the existing versioned static asset helper. Opt in with `data-*` attributes rather than selectors tied to styling. Enhance the form's `submit` event, not the button's `click`, so keyboard and pointer use follow the same path.
- **Keep Go in charge.** Use the same form action and server-side validation for both paths. Keep host and cross-origin checks intact. When an enhancement needs a different response, opt in explicitly: use an empty success response when no markup is needed, or render the affected HTML with the same Go templates used for the full page. Don't add a parallel client-side view or data model.
- **Handle pending and failed requests.** Prevent duplicate submits while a request is pending. Update the UI only after confirmed success. On failure, show an accessible message and leave a way to try again or refresh; don't silently submit a second POST. Update only the affected part of the page, keep the user near where they were, and move focus to a sensible nearby control if the focused element is removed.
- **Keep the build Go-only.** No CDN scripts, Node build, or frontend framework. Reconsider a small, locally served library only when several concrete interactions repeat enough request and DOM-update code that the library would simplify the app. The no-JavaScript path still applies.
- **Test both paths.** Use the existing Go handler and chromedp tests. For an enhanced form, verify the native submission with JavaScript disabled and the enhanced behaviour with it enabled. Cover failures as well as success, and check focus or scroll position where the interaction promises to preserve them.

## Tests

Tests don't touch the network. YouTube doesn't document the feeds and pages we read so the tests run against responses captured from YouTube instead.

For anything that depends on time, use `testing/synctest` so the code under test doesn't need a clock parameter just for tests.

The browser tests in `internal/web` drive headless Chrome with chromedp. They need Chrome installed and are skipped without it, or with `-short`.
