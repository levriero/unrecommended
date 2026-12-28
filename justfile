check:
    @files="$(gofmt -l .)"; if [ -n "$files" ]; then echo "gofmt would change:"; echo "$files"; exit 1; fi
    go vet ./...
    go fix -diff ./...
    golangci-lint run ./...
    actionlint
    REQUIRE_CHROME=1 go test -race ./...

release-review:
    #!/usr/bin/env bash
    set -eu
    tag=$(gh release view --json tagName --jq .tagName)
    git log --first-parent --reverse --format='%h %s' "$tag..HEAD"
    awk '/^## / { if ($2 != "Unreleased") exit } { print }' CHANGELOG.md
