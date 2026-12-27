# Security policy

## Supported versions

TitoMail has no releases yet. Security fixes are made on the `main`
branch, so run a build of the latest `main`.

## Reporting a vulnerability

Please don't report vulnerabilities in public issues, pull requests or
discussions.

Report them privately through GitHub's
[private vulnerability reporting](https://github.com/charles2ke/Open-Mail/security/advisories/new)
(**Report a vulnerability** on the repository's **Security** tab). If that
isn't available, open an issue that asks for a private way to send a
report, without any details of the vulnerability.

Include as much of the following as you can:

- the affected part, such as SMTP, IMAP, the web interface or the
  `titomail` commands, and the commit you tested;
- steps to reproduce the problem, or a proof of concept;
- the impact, as you understand it;
- any settings needed to reproduce it that differ from the defaults.

Please allow time for a fix to be released before you disclose the
vulnerability publicly.

## Deploying securely

The [Security](README.md#security) section of the README describes how
TitoMail protects accounts and data. Also see the notes on
[reverse proxies](README.md#behind-a-reverse-proxy),
[backups](README.md#backups) and the
[audit log](README.md#audit-log).
