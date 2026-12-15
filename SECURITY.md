# Security policy

This policy tells you which versions receive security fixes, how to report a vulnerability privately and what falls inside the scope of the project, so a report reaches the maintainers before it reaches the public.

## Supported versions

Only the latest minor release line receives security fixes. At the time of writing that is `v0.1.x`; once a newer minor version is published, older minor lines stop receiving fixes. Fixes are released through the automatic release pipeline on every merge to `main`.

## Reporting a vulnerability

Report vulnerabilities privately through GitHub Security Advisories on this repository: open the [Security](https://github.com/Stone-IT-Cloud/tofuops/security) tab and choose **Report a vulnerability**. Do not open a public issue, a pull request or a discussion for a suspected vulnerability, and do not include live AWS credentials, secret values or account identifiers beyond what is strictly necessary to reproduce the problem.

Include in the report the affected version (`tofuops version`), the command or workflow involved, the steps to reproduce, the observed and expected behaviour, and any proof of concept you can share safely.

## Scope

In scope:

- the `tofuops` binary: command parsing, the guard of `run plan` and `run apply`, the approval gate of destructive commands, the check catalogue, the import audit and block generator, the secret payload model and the child environment loader;
- AWS interactions: STS, S3, KMS, IAM, DynamoDB, SSM and Secrets Manager calls, the policies and trust documents tofuops writes, and the safety invariant that read-only commands issue no mutating AWS call;
- secret handling: any path where a secret value could reach stdout, stderr, the audit log, an error message or a file outside the configured child-process environment, and the sealing of GitHub environment secrets;
- the CI/CD workflows in `.github/workflows/`: action pinning, permissions, untrusted pull request handling and release integrity;
- the local guardrails: `.pre-commit-config.yaml`, `.golangci.yml`, `.semgrep/rules.yml` and `scripts/`.

Out of scope:

- vulnerabilities in OpenTofu, Terraform, AWS services, Go or other third-party tools and libraries — report those upstream;
- misconfiguration of your AWS account, IAM policies or state bucket that tofuops reports as a finding, and findings produced by `tofuops check`;
- leaked credentials, state files, tfvars files or secret payloads committed to your own repositories;
- denial of service caused by deliberately huge state files, repositories or payloads on a local machine;
- feature requests, documentation typos and questions about usage — open a regular issue or discussion instead.

## Response expectation

Maintainers aim to acknowledge a report within seven days, to confirm or dispute the impact within thirty days, and to agree on a coordinated disclosure date with the reporter. Timelines are best effort on a volunteer-maintained project; a fix ships in the next release on `main`, and the advisory is published once the fix is available.
