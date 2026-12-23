# Contributing

Describe the behavior and how to reproduce it in a GitHub issue. Keep examples synthetic. Report vulnerabilities through the private channel in [SECURITY.md](SECURITY.md).

Open one focused pull request against main. Include the verification you ran. CI checks source, scans public content, and reviews dependencies. The required review status is tied to the pull request head. Changes to workflow policy, dependency manifests, and scripts need a maintainer decision. Changes to source, tests, and documentation can merge through automation after the checks and the review pass.

The server is a Go program; `go.mod` names the Go version. Run `go vet ./...`, `go test -shuffle=on ./...` and `gofmt -l .`, which must print nothing. After a change of dependencies, run `go mod tidy` and commit `go.mod` and `go.sum`. The contract cases and the scripts are Python 3.12: run `ruff check .` and `python3 -m pytest -q tests` with the versions that `.github/workflows/ci.yml` installs. For installation changes, build the program, then run it from outside the checkout. Use GitHub Issues for work beyond the pull request.
