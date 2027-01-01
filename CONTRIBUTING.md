# Contributing

Thank you for helping. The first part is for a first contribution. The part [For maintainers](#for-maintainers) is about merging and releases.

Much of this project is written with AI agents and reviewed before it is merged. AI-assisted contributions are welcome when you understand the change and have tested it yourself.

Everyone here follows the [code of conduct](CODE_OF_CONDUCT.md). Report vulnerabilities through the private channel in [SECURITY.md](SECURITY.md), not in a public issue.

## Your first contribution

### 1. Pick or ask

Choose an [open issue](https://github.com/mikomiel/vikunja-agent-mcp/issues), for example one labelled [good first issue](https://github.com/mikomiel/vikunja-agent-mcp/labels/good%20first%20issue), and write a comment that you want to work on it. For a new idea, a bug or a question, [open an issue](https://github.com/mikomiel/vikunja-agent-mcp/issues/new/choose) first. A small fix, such as a typo, needs no issue.

### 2. Set up

You need Git, Go (`go.mod` names the version) and Python 3.12 or later. The steps below are for Linux and macOS. You do not need a Vikunja server: the contract cases use a fake one.

Fork the repository on GitHub, clone your fork and make a branch. Then make a Python environment outside the checkout, with the versions that [ci.yml](.github/workflows/ci.yml) installs:

```sh
python3 -m venv /tmp/vikunja-agent-mcp-venv
. /tmp/vikunja-agent-mcp-venv/bin/activate
pip install pytest==9.2.0 ruff==0.17.4
```

### 3. Change and check

Run these from the root of the checkout:

```sh
gofmt -l .                # must print nothing
go vet ./...
go test -shuffle=on ./...
ruff check .
python3 -m pytest -q tests
go build -o /tmp/vikunja-agent-mcp ./cmd/vikunja-agent-mcp
python3 tests/contract/run.py -- /tmp/vikunja-agent-mcp
```

The last command runs the [contract cases](tests/contract/README.md): they call the tools of the built program and check the results and the board. Add `--http` before `--` to run them over HTTP. CI runs both on Linux, and also runs `go test` with `-race`. On macOS and Windows, the CI job `platforms` builds the program, runs `go test` and runs the contract cases over stdio. It is not a required check.

- A change of behavior needs a test or a contract case, and an update of the documentation that describes it.
- After a change of dependencies, run `go mod tidy` and commit `go.mod` and `go.sum`.
- For a change to installation, build the program and run it from outside the checkout.
- Use synthetic data only. The repository is public, and CI scans the files, the history and the commit messages for secrets, private IP addresses, internal host names and home directory paths. Removing such a text in a later commit is not enough: rewrite the commit that added it.

### 4. Open the pull request

Open one focused pull request against `main` and include the checks that you ran. Use [Conventional Commits](https://www.conventionalcommits.org/) in the title, such as `fix: ...`, `feat: ...` or `docs: ...`. In an automatic merge, the title and the description become the commit on `main`, so write release footers such as `BREAKING CHANGE:` in the description. The automatic merge removes `Co-authored-by` lines from that text.

### What happens next

1. **First run.** Until your first pull request here is merged, GitHub does not start the workflows before a maintainer approves them. This can also apply to later pushes.
2. **Checks.** `checks`, `public-content`, `dependency-review` and `real Vikunja` are required. `real Vikunja` runs the contract cases on a real Vikunja server. The workflows that run your code use no repository secrets, so a pull request from a fork misses nothing.
3. **Review.** The required status `review` waits for an approval of your latest commit. An automated reviewer, the GitHub App `ecomwizards-gandalf[bot]`, posts reviews. It runs outside this repository. It can ask for changes. On a pull request from a fork, a maintainer starts its review and, after its approval, must approve the same commit too. Push new commits to the same branch; each new commit needs a new approval.
4. **Merge.** Your branch has to be up to date with `main`. A workflow squash-merges the pull request when the required checks pass, the automated reviewer has approved the latest commit, nobody asks for changes and you changed only `cmd/`, `internal/`, `tests/`, `docs/`, `README.md` or `CHANGELOG.md`. A change of any other file, such as a workflow, a script, `go.mod` or this page, waits for a maintainer. A maintainer also merges every pull request from a fork, and one that only a maintainer approved.
5. **Release.** A person decides when to release. A merge alone releases nothing.

No response time is promised. On the maintainer's own pull requests, the automated review usually arrived within minutes. Steps that need a maintainer depend on one person. If nothing happens, you are welcome to add a comment to the pull request.

## For maintainers

### Merging

The protected branch `main` requires `checks`, `public-content`, `dependency-review`, `real Vikunja` and `review`, with the branch up to date. [.github/merge-guard.toml](.github/merge-guard.toml) names the reviewer, the required checks and the paths that automation may merge; [merge-guard](https://github.com/mikomiel/merge-guard) does the merge. Changes to workflow policy, dependency manifests and scripts need a maintainer decision. Changes to source, tests and documentation can merge through automation after the checks and the review pass, but a pull request from a fork always needs a maintainer. After each merge, [merge-guard-advance.yml](.github/workflows/merge-guard-advance.yml) brings one approved pull request of this repository up to date with `main`; its checks then run again. Use GitHub Issues for work beyond the pull request.

When you squash-merge by hand, take the commit title and message from the pull request title and description. GitHub's default message holds the commit messages, so a release footer in the description would be lost.

### Releases

Release Please prepares a release pull request from the Conventional Commit titles. A release needs two approvals of a maintainer: the merge of this pull request, and later the approval of the job `pypi`. Before the merge, all jobs of [release-wheels.yml](.github/workflows/release-wheels.yml) on this pull request have to be green: they run the program on Linux, macOS and Windows, on both architectures, and the release does not repeat this. The tag then starts [release.yml](.github/workflows/release.yml): `wheels` builds one wheel for each platform with `scripts/build_wheels.py` and runs the program on Linux, `pypi` waits until a maintainer approves it on the page of the workflow run, and then uploads the wheels to PyPI with trusted publishing (the jobs after it wait too), `image` builds the container image from the same wheels, pushes it to GHCR with an attestation, runs it, and tags it (including `:latest` when the version is not older than the latest published release), and `finalize` verifies the image attestation, writes the immutable image digest into the draft GitHub release notes, checks PyPI, attaches and attests the files, and publishes the immutable GitHub release last. Then `registry` publishes `server.json` to the MCP registry; nothing depends on it, so it cannot hold back the release. If a job fails, run the failed jobs again. A new package on GHCR is private, and the registry refuses it until the owner makes it public. Do not upload a file or publish a draft by hand. To continue a failed release, run the failed jobs again or run `gh workflow run release.yml --ref vX.Y.Z`. The [release actions](https://github.com/mikomiel/merge-guard/blob/main/docs/release-actions.md) describe the checks and their refusals.

A pull request that changes `go.mod`, `scripts/build_wheels.py`, the `Dockerfile`, `server.json` or a release workflow also runs release-wheels.yml, which builds all wheels and the image, and runs the program from them. It is not a required check.

`server.json` is a template: leave `@VERSION@` in it. To update `mcp-publisher`, change its version and checksum in `scripts/registry_entry.sh`.
