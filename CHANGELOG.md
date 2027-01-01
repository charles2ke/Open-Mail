# Changelog

Notable changes to TitoMail are recorded here.

## Unreleased

- Update Go and web dependency locks.
- Store the initial setup URL in a private file instead of server logs.
- Audit end-to-end test dependencies in the security workflow.
- Add opt-in AI spam classification through a configured OpenAI-compatible endpoint.
- Add two-factor authentication (TOTP) with recovery codes, and app passwords for mail, calendar and contacts apps.
- Add two-way calendar and contacts sync over CalDAV and CardDAV.
- Add spam scoring with an administrator threshold and a filter that each user trains. It is on by default.
- Add optional virus scanning with ClamAV and a quarantine.
- Add `titomail import` to copy mailboxes from other IMAP servers.
- Upgrade the database on first start. Older versions can't use it afterwards, so make a backup before updating.
