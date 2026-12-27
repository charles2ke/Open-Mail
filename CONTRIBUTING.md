# Contributing

## Development setup

Install Go 1.26 or newer, Node.js 20.19+ or 22.12+, and `make`. The
[README](README.md) has local setup and deployment instructions.

## Tests

Before submitting a pull request, run:

```sh
make test
make e2e
```

`make test` runs `go vet` and the Go tests with the race detector. `make e2e`
runs the Playwright browser tests; install Chromium first with
`cd e2e && npm ci && npx playwright install chromium`.

Add focused tests for behavior changes. Do not skip tests to make a change
pass; explain any environment limitation in the pull request.

## Pull requests

Keep changes focused, include the reason for the change, and note the tests
you ran and any checks that could not be completed. Do not commit credentials
or other secrets. Report security issues privately as described in
[SECURITY.md](SECURITY.md), not in a public pull request.

## Releases

There are no published releases yet. Update [CHANGELOG.md](CHANGELOG.md)
for user-facing changes before creating a version tag. The build derives
its version from that tag.
