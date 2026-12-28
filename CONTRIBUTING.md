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

Keep each pull request focused and ready to ship on its own. Use a short imperative title, for example “Link to the previous page of videos”. We squash merge into `main`.

For changes that affect users or operators, add a plain English entry under `## Unreleased` in [CHANGELOG.md](CHANGELOG.md). Put any required upgrade steps first. Skip internal changes. For schema changes, test the migration and explain whether users can roll back.

## Planning releases

Label PRs `feature`, `enhancement`, `bug`, `security`, `documentation`, `dependencies` or `internal`. Add `breaking` if an upgrade requires action. Use milestones for work needed to meet a specific release goal. Reserve `v1.0.0` for requirements for the first stable release.

About once a fortnight, review what's ready. Cut a minor release when you can explain why the improvements together warrant an upgrade. A substantial feature can justify a release on its own. Skip a cycle if there's little to ship. Use a patch for fixes that can't wait. Release urgent security, data loss and serious regression fixes promptly.

## Preparing a release

1. Fetch tags and run `mise exec -- just release-review` on up-to-date `main`. Compare the changes since the latest published release with `Unreleased`. Check for missing notes, especially changes to configuration, storage and deployment.
2. Open a dedicated `Prepare vX.Y.Z` PR. Leave an empty `## Unreleased` heading above `## vX.Y.Z`. Put required actions under `### Before upgrading` first, including any backup and rollback advice. Summarise why to upgrade and combine related entries. Use `###` for any other groups so the publisher includes them in the notes.
3. Check the setup guides. If the schema changed, add a dump of the final schema with test data to `internal/store/testdata/schema`. Run `mise exec -- just check`. Verify the image starts both with a fresh database and after upgrading from the previous release.
4. Recheck any changes merged during review. The maintainer merges the PR and tags the reviewed merge commit `vX.Y.Z`. Pushing the tag runs CI, checks the image and publishes the image and GitHub release using the matching changelog section.

If `main` contains unrelated changes when an urgent patch is needed, branch from the affected release tag, include only the fix and its release notes, and bring the fix and notes back to `main`.
