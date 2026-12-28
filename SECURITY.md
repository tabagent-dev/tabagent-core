# Security Policy

## Reporting a Vulnerability

Please **do not** report security vulnerabilities through public GitHub issues.

Instead, report vulnerabilities privately through **GitHub Security Advisories** ("Security" -> "Advisories" -> "Report a vulnerability") on this repository. Include:

- A clear description of the vulnerability and affected package(s)
- Minimal reproduction steps or a proof-of-concept test
- Expected impact (such as credential exposure, command injection, path traversal, or process-isolation bypass)

We aim to acknowledge reports within 72 hours and coordinate a fix before public disclosure.

## Credential & Isolation Guidelines

- Never hardcode or commit API keys, OAuth tokens, session transcripts, or host configuration files.
- Live integration tests must mount credentials strictly read-only (`0600` file mode inside `0700` directories) and copy them into ephemeral memory (`tmpfs`) inside isolated containers.
- Managed subprocesses must preserve explicit environment allowlists/isolation and never leak secret values into structured errors or diagnostic logs.
- No third-party proprietary CLI binaries are distributed through this repository; download verification should validate official origins and cryptographic digests whenever tooling fetches external artifacts.
