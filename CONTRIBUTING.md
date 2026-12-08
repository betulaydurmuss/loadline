# Contributing

Issues and pull requests are welcome.

- Keep to the standard library; loadline has no dependencies and should stay
  that way.
- Run `go test -race ./...` and `golangci-lint run` before opening a pull
  request. The engine tests send real requests to `httptest` servers, so a
  change to how load is sent or measured can be tested the same way.
- Never point a test, an example or the demo at a host you do not control.
  The guard that keeps load on loopback is not to be loosened by default.
- The panel is plain HTML, CSS and JavaScript under `internal/server/ui`.
  The content security policy forbids inline scripts and styles, including
  `style` attributes; set sizes from JavaScript instead.
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/).
