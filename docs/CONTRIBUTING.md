# Contributing to Orion-Belt

Thank you for considering a contribution to **Orion-Belt**.

Orion-Belt is an infrastructure and security-focused project, so we value
**clarity, correctness, security, and thoughtful design** in all contributions.

---

## Ways to Contribute

There are many ways to contribute, including:

* Reporting bugs
* Suggesting features or improvements
* Improving documentation
* Adding tests
* Implementing new features
* Reviewing pull requests
* Building plugins or integrations

---

## Reporting Bugs

If you find a bug, please open an issue and include:

* A clear and descriptive title
* Steps to reproduce the issue
* Expected behavior
* Actual behavior
* Environment details (OS, Go version, config, etc.)
* Relevant logs or error messages

If the issue is security-sensitive, **do not open a public issue**.
Please see the [Security](#security) section below.

---

## Feature Requests

Feature requests are welcome.

When proposing a feature, please include:

* The problem you are trying to solve
* Why existing functionality is insufficient
* A suggested approach or design (if possible)

Well-thought-out proposals have a much higher chance of being accepted.

---

## Development Setup

### Requirements

* Go **1.27.5+** (pinned in `go.mod`)
* PostgreSQL (or another supported database)
* Make
* SSH client (for testing)
* Optional: Docker (compose lab), QEMU + cloud-image-utils (QEMU lab), `nfpm` (local packages)

### Clone the Repository

```bash
git clone https://github.com/orion-belt-dev/orion-belt.git
cd orion-belt
```

### Build

```bash
make build
```

### Run Tests

```bash
make test
make cve                    # 0-CVE gate (govulncheck)
ORION_CVE_E2E=1 go test ./e2e/cve/ -v
```

Coverage and microbenchmarks (when touching hot paths such as recording):

```bash
go test ./pkg/... -coverprofile=/tmp/ob.cov
go tool cover -func=/tmp/ob.cov | tail
go test ./pkg/recording/ -bench=. -benchtime=200ms
```

Target is higher package coverage over time; new packages should bring tests. Lab depth: [E2E_TEST_PLAN.md](E2E_TEST_PLAN.md). Before a release: [RELEASE_SMOKE.md](RELEASE_SMOKE.md) / `make release-smoke` ([V1_RELEASE_CRITERIA.md](V1_RELEASE_CRITERIA.md)).

### Integration suites

The tests below exercise whole request paths against a real PostgreSQL
started by `internal/pgtest` (a container, or `ORION_TEST_POSTGRES_DSN`).
Without either they skip. In CI they run in the Coverage ratchet job, on
GitHub-hosted runners that have Docker. The Test job on the local runners has
no Docker daemon and skips them.

| Path | Suite |
|---|---|
| Authentication: key, password+TOTP, WebAuthn, JWT and API-key logins, MFA, browser bootstrap | `pkg/api/auth_flows_test.go`, `pkg/api/webauthn_flow_test.go`, `pkg/api/security_test.go` |
| Sessions through the gateway: SSH proxying, exec, recording, denials, anomaly flags | `pkg/server/gateway_test.go`, `pkg/server/gateway_paths_test.go` |
| Console terminal sessions | `pkg/api/terminal_test.go` |
| JIT access: request, approve/reject, risk policy, explanations, compliance reports | `pkg/api/core_handlers_test.go`, `pkg/api/risk_test.go`, `pkg/api/explain_test.go`, `pkg/api/reports_compliance_test.go` |
| Plugin hooks: access_request/access_granted on the JIT path, post_auth and session_start/end on the gateway, disabling a plugin | `pkg/api/plugin_hooks_test.go`, `pkg/server/plugin_hooks_test.go` |

Run one path with `-run`, e.g. `go test ./pkg/server -run Gateway`.

### Coverage ratchet

We are raising unit coverage toward ~80%, one package per PR. `coverage-baseline.txt`
records what each package currently achieves, and CI fails if any package drops
below its recorded value — it does **not** require 80% everywhere today.

```bash
make coverage-check         # what CI runs: fail on any per-package regression
make coverage-baseline      # re-record after adding tests, then commit the diff
```

Raising one package is a good first contribution — pick one with a low number in
`coverage-baseline.txt` (`pkg/database`, `pkg/agent`, and `pkg/client` are the
largest gaps) and work through it. Two things we ask for:

* **Cover branches, not lines.** Exercise error paths, boundaries, and the
  behaviour a comment claims — not just the happy path taken for the percentage.
* **Don't pad.** Error returns that are unreachable by construction (for example
  `aes.NewCipher` on an already-validated 32-byte key) are fine to leave
  uncovered. A package sitting below 100% for that reason is expected.

### Performance benchmarks

Session establishment and gateway throughput are benchmarked, gated against
`perf-baseline.txt`, and run nightly. Every PR runs one iteration of each
benchmark to catch breakage, but timing is only gated nightly — a busy shared
runner can't fail your PR.

```bash
make bench          # run once, print results
make perf-check     # what the nightly job runs: fail on regression
```

Worth running locally before merging anything on the auth or proxy path. Full
details — what's measured, the tolerances, how to re-record the baseline — in
[BENCHMARKS.md](BENCHMARKS.md).

### Packages & labs

```bash
make packages               # deb/rpm/apk → dist/
make lab-compose-up         # multi-distro Docker agents
make lab-qemu-start         # full QEMU E2E bring-up (cleans by default)
```

See [lab/README.md](../lab/README.md), [PACKAGING.md](PACKAGING.md), and the QA plan [E2E_TEST_PLAN.md](E2E_TEST_PLAN.md).

---

## Coding Guidelines

Please follow these guidelines to keep the codebase consistent and maintainable:

* Use `gofmt` and `go vet`
* Prefer clarity over cleverness
* Write small, focused commits
* Add tests for new functionality
* Avoid breaking public APIs without discussion
* Keep security implications in mind at all times

---

### Errors

Follow [ERROR_HANDLING.md](ERROR_HANDLING.md): give errors the caller can act
on an `apperr` kind, wrap the rest with context, and answer API failures with
`s.fail(c, err)` so internal detail is logged, never returned.

## Commit Messages

Use clear and descriptive commit messages.
A good format is:

```
component: short description

Optional longer explanation if needed
```

Example:

```
agent: add heartbeat retry mechanism
```

---

## Pull Request Process

1. Fork the repository
2. Create a feature or fix branch
3. Make your changes
4. Ensure tests pass
5. Open a pull request against `master`
6. Clearly describe **what** and **why**

Every pull request into `master` needs two approving reviews, including the
code owner's, and an approval after the last push. All review threads must be
resolved before merge.

Keep security-relevant changes (authentication, authorization, the gateway,
the agent, recording, install scripts) in small pull requests, one concern
each, so each can be reviewed properly. Split large features into a series of
pull requests.

Pull requests may be reviewed for:

* Code quality
* Security implications
* Architectural consistency
* Documentation impact

When changing the HTTP API, update **`docs/openapi/openapi.yaml`** (served at `/api/v1/openapi.yaml`).  
When changing `/ui` behavior, update **`docs/SRS-UI.md`** so the SRS stays the acceptance baseline.
For any change under `web/ui`, run `npm ci && npm run lint && npm run build` there
(Node 26) and commit the rebuilt `web/static`. CI fails on a lint warning or a
stale bundle. The lint config (`web/ui/.oxlintrc.json`) includes the
accessibility rules: tie every label to its control (`htmlFor`/`id`), name
icon-only buttons and filter selects with `aria-label`, and put wide tables in
`<section className="table-scroll" tabIndex={0} aria-label="…">`. Colour text
with the `--*-text` tokens in `theme.css`, which meet WCAG AA in both themes.

Dependabot groups version updates for every ecosystem into one weekly pull
request. It does not build the console, so when that pull request touches
`web/ui`, a maintainer rebuilds `web/static` on its branch before merging.

Please be patient — reviews may take time.

---

## Security

If you discover a security vulnerability, **do not disclose it publicly**.

Please report it privately, either through a
[GitHub security advisory](https://github.com/orion-belt-dev/orion-belt/security/advisories/new)
or by emailing **[maintainers@orion-belt.dev](mailto:maintainers@orion-belt.dev)**. See
[SECURITY.md](../SECURITY.md) for what to include and what to expect.

---

## License

By contributing to Orion-Belt, you agree that your contributions will be licensed under the project's license, the **GNU Affero General Public License v3.0 only** (see [LICENSE](../LICENSE)).

---

## Contributors

Thanks to everyone who has contributed to Orion-Belt:

* [@mozinfra](https://github.com/mozinfra)
* [@mdarguechi](https://github.com/mdarguechi)
* [@zrougamed](https://github.com/zrougamed)
* [@alexmchughdev](https://github.com/alexmchughdev)
* [@SvenNellerz](https://github.com/SvenNellerz)
* [@OtchereDev](https://github.com/OtchereDev)

---

## Questions and ideas

Ask questions and propose changes in [GitHub issues](https://github.com/orion-belt-dev/orion-belt/issues)
or on [Discord](https://discord.gg/w62S8jxTHJ). For anything larger than a
small fix, open an issue first so the design can be agreed before you write
the code.
