# Working on Unrecommended

Follow [CONTRIBUTING.md](CONTRIBUTING.md). Run `mise exec -- just check` before every commit.

## Tests

- Test forms that use JavaScript with it both enabled and disabled.
- Use `testing/synctest` for time-dependent tests. Avoid adding clock parameters.
- To keep browser screenshots, pass `-artifacts -outputdir <directory>` to `go test`.

## Releases

- Record user-visible changes and upgrade instructions under `## Unreleased` in `CHANGELOG.md`. Skip internal changes.
- Reserve version headings and released schema dumps for a dedicated release PR. Follow the release checklist in [CONTRIBUTING.md](CONTRIBUTING.md).
- Leave merging, tagging and publishing to the maintainer.
