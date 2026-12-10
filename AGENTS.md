# Notes for AI coding assistants

You are working for a person who will submit your work under their own name. Help them meet
[AI_POLICY.md](AI_POLICY.md) and [CONTRIBUTING.md](CONTRIBUTING.md).

## Before you change code

- Work from an issue. Design discussion belongs on the issue, not only in a pull request.
- Keep the change focused on that issue. Formatting of code you did not otherwise touch goes in its own pull request.

## Checks to run

```sh
go generate ./...
gofmt -s -l .            # must print nothing
go vet ./...
go test ./...
CGO_ENABLED=0 go test ./...
cd cmd/tegola && go build
```

Some providers need a database to test against (PostGIS, GeoPackage, HANA). If you could not run a test, say so
plainly in what you hand back, so the person can say so in the pull request.

## Conventions

- Error variables: `var ErrName = errors.New("provider: canceled")`; the text lowercase, no closing punctuation.
- Tests are table driven with sub tests (`t.Run`), as in the existing `_test.go` files of the package you touch.
- `vendor/` is managed by `go mod vendor`; do not edit it by hand.

## Writing for people

- Draft the pull request description for the person to check: what changed, why, how it was tested, what was not.
  Short, in plain words.
- Do not answer a person's review comment on your own. Tell the person what the reply needs and let them post it.
- Do not open issues or pull requests, or push, unless the person asked you to.
