# Security Policy

## Reporting a Vulnerability

**Please do not report exploitable vulnerabilities through public GitHub issues, pull requests, or discussions.**

Report vulnerabilities privately through GitHub:
[**Security → Report a vulnerability**](https://github.com/chaobo8484/anser/security/advisories/new).

Reserve private reports for exploitable trust-boundary vulnerabilities where public disclosure would put users at risk before a fix ships. For hardening suggestions, defense-in-depth improvements, or non-security bugs, open a normal public issue or pull request.

### Required Information

Every report should be concise and cover **one issue per advisory** (please do not bundle unrelated findings into a single report). Include:

- The affected component (desktop app, canvas web proxy, terminal, agent integration, local services, updater, or build/packaging)
- The exact Anser release version or `main` commit hash, and operating system
- A complete, self-contained, end-to-end reproducer verified against the running app or a local build on the latest release or `main`
- The trust boundary crossed: who the attacker is, what access they start with, and what capability they gain

AI-assisted research is welcome when a researcher personally verifies the complete reproducer end to end against a running build and confirms it crosses a trust boundary in our threat model below. Reports that bundle unrelated issues, rely only on mocked unit tests, omit a working end-to-end reproducer, or fall outside the threat model may be closed without follow-up.

## Threat Model & Scope

Anser is a local-first desktop workspace that intentionally runs terminals, coding agents, web pages, and Git with the local user's permissions and connects to services the user explicitly authorizes.

### In Scope

Real trust-boundary crossings on a properly configured installation:

- **Credential boundary leaks**: Anser secrets or credentials (browser cookies, agent tokens, API keys, saved connection credentials) reaching a process, host, web page, or remote party that should not have them
- **Privilege / IPC / proxy boundary bypasses**: a canvas web node, embedded page, deep link, terminal, or agent gaining capabilities outside what the user authorized
- **Injection from untrusted input**: command, argument, path, or script injection triggered by repository content, branch names, file names, web page content, URL schemes, or imported data
- **Unauthenticated access**: reaching a local or network-reachable Anser service without valid authorization

### Out of Scope

- **Same-user local execution**: anything that requires already running code or shell commands as the same local OS user
- **Best-effort mitigations vs. hard guarantees**: heuristic redaction, LLM prose relayed to a service the user explicitly connected, or data stored in owner-only local files
- **Non-security bugs & privacy/UX tweaks**: crashes without exploitability, diagnostic mismatches in user-initiated reports, or general code-hardening suggestions with no attacker
- **Third-party software**: vulnerabilities in third-party agents, CLIs, runtimes, or upstream dependencies unless Anser's use of them makes the problem worse

## Supported Versions, Advisories & Disclosure

- **Supported versions**: Fixes land on `main` and ship in the next release. Verify against the latest release or `main` before reporting.
- **Bug bounties**: Anser does not currently run a bug bounty program.
- **CVEs**: Anser does not request or assign CVEs.
- **Advisories**: Published GitHub Security Advisories are reserved for Critical vulnerabilities that require urgent user notification to upgrade.
- **Credit**: Confirmed fixes are credited in commit trailers (`Reported-by:`) and release notes, including named co-researchers when requested.
- **Disclosure**: We prioritize fast fixes over extended embargoes. For Critical vulnerabilities, please allow a reasonable window for a release containing the fix to ship before publishing exploit details.
