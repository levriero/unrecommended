# Working on Unrecommended

Follow [CONTRIBUTING.md](CONTRIBUTING.md), and run `mise exec -- just check` before every commit.

## Tests

- To see the pages a browser test opens, run it with `-artifacts -outputdir <directory>`, which keeps its screenshots.
- Use `testing/synctest` for anything that depends on time, instead of adding a clock parameter to the code.
- Test a form that JavaScript enhances both with JavaScript on and with it off.

## Schema changes

`internal/store/testdata/schema` holds a database dump for each released schema version, which the tests upgrade. Add one when a release changes the schema.

## Releases

When you prepare a release, write its notes in a `## vX.Y.Z` section of `CHANGELOG.md`. The release fails without that section.
