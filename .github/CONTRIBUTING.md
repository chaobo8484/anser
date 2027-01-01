# Contributing to Anser

Thanks for contributing to Anser.

> [!IMPORTANT]
> **PR creation is currently limited to repository collaborators.** Community members are welcome to open [issues](https://github.com/chaobo8484/anser/issues/new/choose) for bugs and feature requests; maintainers may invite contributors or reopen PR creation later. Please report security issues privately as described in [`SECURITY.md`](https://github.com/chaobo8484/anser/blob/main/.github/SECURITY.md).

## Local Setup

Requirements: Go 1.26+, Wails CLI v3.1.0, Task 3.x, Node 24, pnpm 10, and WebView2 on Windows. See the [README](https://github.com/chaobo8484/anser/blob/main/README.md) for details.

```bash
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend build               # produces frontend/dist, needed by the Go embed
go build .
task dev                                # run the Wails app in development mode
```

## Branch Naming

Use a clear, descriptive branch name that reflects the change, such as `fix/canvas-pan` or `feat/plugin-entry`. Avoid vague names like `test`, `misc`, or `changes`.

## Commit Messages

Write all commit messages in English. Keep them concise and focused on why the change is made. Avoid mixing unrelated changes in one commit.

## Code Guidelines

- Keep changes scoped to a clear user-facing improvement, bug fix, or refactor.
- Anser targets Windows, macOS, and Linux. Guard platform-specific code and build paths with `path` helpers.
- Keep canvas web nodes and proxy behavior safe for untrusted pages; never weaken origin, cookie, or iframe isolation without explaining the boundary in the PR.
- Keep settings production-safe: never weaken existing localStorage/event or canvas behavior without updating related tests/docs.
- Follow existing project structure, naming, and styling. Keep generated build artifacts out of commits.
- For UI work, verify light/dark themes, zoom levels, and keyboard behavior where relevant.

## Checks Before Opening a PR

Run these before pushing:

```bash
pnpm --dir frontend exec tsc --noEmit
pnpm --dir frontend build
go build .
go vet .
go test -run '^$' .
```

CI runs these checks on every pull request and push to `main`. They are advisory unless a maintainer enables required checks.

## Pull Requests

Fill in the PR template clearly: problem, what changed, testing, risk, and performance impact. For UI or behavior changes, attach before/after screenshots or videos when possible. Keep each PR small and focused on one topic. Do not include release version changes unless a maintainer asks. Do not force-push or delete `main`.

## Getting Help

Open an [issue](https://github.com/chaobo8484/anser/issues/new/choose) for bugs and feature requests.
