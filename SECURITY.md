# Security guidance

AuthDock is an educational development alpha for local use with synthetic data. It has no production authentication, operator identity provider or real invitation delivery. Keep real identities, credentials, application data and production infrastructure out of this environment.

## Reporting a concern

**Keep sensitive details out of public issues, pull requests, discussions and workflow logs.** This includes reproduction steps that expose a vulnerability, exploit code, database dumps, connection strings, logs, recipient addresses, invitation secrets and digests.

No private reporting channel is currently listed here. If you need one, open a public issue asking the maintainer to arrange a private channel. Include only the request for contact. Wait until you can verify the private destination before sharing any details.

In private, provide the affected revision, component, expected and observed behavior, and minimal steps using synthetic data. Redact identifiers and secrets. If a credential was exposed, revoke or rotate it and review where it may have been copied.

## Boundaries to protect

- **Tenant isolation.** Trusted code must establish tenant and subject before querying. A client-supplied selector or UUID cannot establish authority. Keep explicit filters, transaction-local scope and forced RLS together.
- **Platform operations.** Credentials that can execute platform functions can assert an actor ID. Keep migration, runtime, provisioning, lifecycle and invitation credentials separate. The HTTP process needs only the runtime login.
- **Invitations and audit.** Treat addresses, secrets, digests and audit identifiers as sensitive. Never retain the secret passed to the delivery callback. Reconcile uncertain commits before attempting a new write.
- **Local development.** The API and PostgreSQL example use loopback without TLS. Use dedicated disposable fixtures, separate passwords for all five test logins and restricted access to server logs. PostgreSQL errors can include rejected row data even when the application suppresses driver details.

## Handling credentials

Use the hidden prompts in [Windows setup](docs/SETUP.md) and the [test runner](docs/TESTING.md#2-repeatable-verification). Keep [.env.example](.env.example) free of secrets. Avoid passwords in shell history, source files, screenshots, test output and Git. Process environment variables can pass to child processes. Use a dedicated shell, clear temporary variables and close the shell after testing.

Review the [architecture](docs/ARCHITECTURE.md) before changing authorization, transaction handling, database privileges or delivery. Report failing isolation or privilege tests without sharing sensitive output.
