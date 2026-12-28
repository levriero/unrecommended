# Working on Unrecommended

Run `mise install` to install development tools. Browser tests require Chrome.

Run `mise exec -- just dev` for local development at <http://localhost:8081>, or `just dev <port>` for another copy. Each port has its own database, `unrecommended-<port>.db`. Run `mise exec -- just check` before every commit.

## Development

- Keep forms usable without JavaScript. Test with JavaScript enabled and disabled.
- Use `testing/synctest` for time-dependent tests. Avoid adding clock parameters.
- To keep browser screenshots, pass `-artifacts -outputdir <directory>` to `go test`.
- Add migrations for schema changes. Leave released migrations intact.

## Releases

- Record user-visible changes and upgrade instructions under `## Unreleased` in `CHANGELOG.md`. Skip internal changes.
- Prepare releases in a dedicated PR. Review changes since the previous release and consolidate the notes under `## vX.Y.Z`.
- If the schema changed, add a database dump to `internal/store/testdata/schema` for upgrade tests.
