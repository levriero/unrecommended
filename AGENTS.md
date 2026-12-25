# Working on Unrecommended

Follow [CONTRIBUTING.md](CONTRIBUTING.md). Run `mise exec -- just check` before every commit.

## Tests

- Test forms that use JavaScript with it both enabled and disabled.
- Use `testing/synctest` for time-dependent tests. Avoid adding clock parameters.
- To keep browser screenshots, pass `-artifacts -outputdir <directory>` to `go test`.

## Releases

- Add release notes under `## vX.Y.Z` in `CHANGELOG.md`. The release fails without that heading.
- If the schema changed, add a database dump to `internal/store/testdata/schema` for upgrade tests.
