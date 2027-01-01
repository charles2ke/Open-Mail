# Open-Mail

[![Sponsor](https://img.shields.io/badge/Sponsor-charles2ke-ea4aaa?logo=githubsponsors)](https://github.com/sponsors/charles2ke)

A self-hosted email server with a webmail client and a calendar. It is a single Go binary that receives and sends mail over SMTP,
serves IMAP to desktop and phone mail apps, and embeds a React web interface.
Everything is stored in one SQLite database.

Project page: <https://charles2ke.github.io/TitoMail/>

Demo: <https://charles2ke.github.io/TitoMail/demo/>. It is the web interface
running in your browser with made-up sample data. Nothing is really sent, and
changes are lost when you reload.

![The TitoMail calendar's week view, with London and Tokyo times beside the hours and a world clock](docs/screenshots/26-calendar-week.png)

## Features

**Webmail**

- Conversation view (can be turned off), stars, archive, spam, trash, and
  colored labels.
- Search with Gmail-style operators: `from:`, `to:`, `cc:`, `bcc:`,
  `subject:`, `filename:`, `has:attachment`, `is:unread`, `is:starred`,
  `in:`, `label:`, `before:`, `after:`, `older_than:`, `newer_than:`,
  `larger:` and `smaller:`. There is also an advanced search form.
- Rich-text composer:
  - attachments and address autocomplete;
  - drafts saved automatically;
  - undo send and scheduled send;
  - signatures;
  - secure messages (see below).
- Secure, encrypted messages. Turn on the lock in the composer and choose a
  password, an optional hint and how long the message stays available (1
  day, 1 week or 30 days). Recipients, on any email provider, get an email
  with a link instead of the message. They open the link and enter the
  password, which you give them some other way, to read the message and
  download its attachments, without an account. The message is shown as
  opened in your Sent folder, and you can revoke the link at any time.
- Filters that label, star, archive, mark as read, move or delete incoming
  mail. A vacation responder and contacts are also included.
- Live updates and desktop notifications for new mail.
- Keyboard shortcuts (press `?`), light and dark themes, two densities, a
  reading pane on the right or below, and a phone layout.
- HTML email is sanitized and shown in a sandboxed frame. External images
  are blocked until you allow them.

**Calendar**

- Day, week, month and schedule views. You can have several calendars,
  each with its own color, and show or hide each one.
- Events that repeat daily, weekly, monthly, yearly or by a custom rule. A
  change can apply to one occurrence, to it and the following ones, or to
  all of them.
- Meetings with guests:
  - guests are sent standard iCalendar email invitations (iMIP);
  - they are sent updates and cancellations when the meeting changes;
  - their answers are recorded in the event.
- Invitations you receive show the event in the message, with Yes, No and
  Maybe buttons. They can be added to your calendar as they arrive, only
  when they come from your contacts or people on the same server, or only
  once you answer.
- Sharing with other people on the server. Each person can see only when
  you are busy, see all event details, or make changes.
- Two-way sync of calendars and contacts over CalDAV and CardDAV.
- A secret address that other calendar apps can subscribe to, and import
  and export of `.ics` files.
- Holiday calendars for Australia, Canada, France, Germany, Ireland, Kenya,
  the Netherlands, South Africa, the United Kingdom (England and Wales)
  and the United States.
- Out of office:
  - blocks the time in your calendar;
  - declines invitations to meetings during that time with your message,
    either only new invitations or the ones you already have too;
  - can reply to email with the same message.
- Time zones:
  - the calendar is shown in your own time zone;
  - up to three more zones appear beside the day and week views and in a
    world clock;
  - each event can have its own time zone.
- Keyboard shortcuts for moving between days, weeks and months and for
  changing views.

**Mail server**

- Inbound SMTP (MX) with SPF, DKIM and DMARC verification. The results are
  recorded in an `Authentication-Results` header. Mail is rejected or moved
  to Junk according to the sender's DMARC policy.
- Spam scoring with rules, optional DNS blocklists and a filter that each
  user trains, and optional virus scanning with ClamAV (see
  [Spam and viruses](#spam-and-viruses)).
- An import tool for mailboxes on other IMAP servers (see
  [Moving from another server](#moving-from-another-server)).
- Authenticated submission on ports 587 (STARTTLS) and 465 (TLS).
- An outbound queue:
  - DKIM signing;
  - retries with backoff;
  - bounce messages (DSN);
  - an optional relay (smarthost).
- IMAP4rev2/IMAP4rev1 with IDLE, MOVE, UIDPLUS, SPECIAL-USE, LIST-STATUS and
  more, for desktop and phone mail apps.
- Multiple domains, aliases and catch-all addresses, and per-user quotas.
- An admin console with a DNS record checker and queue management.
- TLS certificates from Let's Encrypt (ACME), or your own certificate, which
  is reloaded automatically when renewed.
- Client autoconfiguration through Thunderbird-style `autoconfig`, Outlook
  `autodiscover` and DNS SRV records.

**Security and operations**

- Two-factor authentication with an authenticator app and recovery codes,
  and app passwords for mail, calendar and contacts apps.
- An audit log of sign-ins, failed sign-ins and administrative changes.
- A list of signed-in browsers, so you can sign out the ones you don't
  recognize. Administrators can sign a user out of every browser.
- Changing or resetting a password, or disabling an account, also
  disconnects the account's mail apps.
- Limits on how long web sessions last and how long they may go unused.
- Online backups, a readiness check for load balancers and container
  health checks, and JSON logs.
- Passwords can be read from files, such as Docker or Kubernetes secrets.

## Screenshots

These come from the [end-to-end tests](e2e/tests). Select an image to see it
at full size.

| A new meeting with guests | The invitation in a guest's inbox |
|---|---|
| ![The new event form with a title, a time, two guests, a location and a description](docs/screenshots/27-calendar-new-meeting.png) | ![An invitation email with the event details and Yes, No and Maybe buttons](docs/screenshots/28-calendar-invitation.png) |
| **Month view with a holiday calendar** | **Sharing and the secret address** |
| ![The month view with a daily standup, other meetings, and Christmas Day and New Year's Day from a holiday calendar](docs/screenshots/30-calendar-month.png) | ![The calendar's sharing settings: a person who can see all event details, the secret iCal address, and import and export](docs/screenshots/31-calendar-sharing.png) |
| **Out of office** | **Time zones and world clock** |
| ![The out-of-office form that declines new invitations and replies to email with a message](docs/screenshots/32-calendar-out-of-office.png) | ![Calendar settings with the time zone, two more zones for the world clock, and how invitations are added](docs/screenshots/33-settings-calendar.png) |
| **Conversation view** | **Dark theme** |
| ![A conversation of two messages in the reading pane](docs/screenshots/04-conversation.png) | ![The inbox and a message in the dark theme](docs/screenshots/15-dark-mode.png) |

| Calendar on a phone | Inbox on a phone | A message on a phone |
|---|---|---|
| ![The calendar's day view on a phone](docs/screenshots/34-mobile-calendar.png) | ![The inbox on a phone](docs/screenshots/20-mobile-inbox.png) | ![A message with an image attachment on a phone](docs/screenshots/21-mobile-conversation.png) |

## Quick start (local)

You need Go 1.26 or newer, Node.js 20.19+ or 22.12+ and `make`.

```sh
make run
```

This builds everything and starts a development server:

| Service     | Address                 |
|-------------|-------------------------|
| Web         | http://localhost:8080   |
| SMTP (MX)   | localhost:2525          |
| Submission  | localhost:1587          |
| IMAP        | localhost:1143          |

The one-time setup link is written to `data/setup-url` with owner-only
permissions; open that URL to create the first administrator. The mail
domain is taken from the administrator's address.

In this mode:

- Passwords are accepted without TLS (`-allow-insecure-auth`).
- Mail for other domains stays in the queue (`-disable-outbound`).

To try it, send messages between two accounts on the same domain. Create
the second account under **Administration → Users**.

## Running in production

### Requirements

- A server with a public IP address. Port 25 must be open in both
  directions; many cloud providers block outbound port 25, in which case use
  a relay (see below).
- A domain name, and the ability to set reverse DNS (PTR) for the server's
  IP address.

### With Docker Compose

1. Edit `docker-compose.yml`: set `TITOMAIL_HOSTNAME` (for example
   `mail.example.com`) and `TITOMAIL_ACME_EMAIL`.
2. Point the A/AAAA records for the hostname at the server, so a
   certificate can be issued.
3. Start the server:

   ```sh
   docker compose up -d
   docker compose cp titomail:/data/setup-url ./setup-url
   cat setup-url
   ```

4. Open the setup link and create the administrator, then securely delete
   the local `setup-url` file. For unattended production setup, prefer
   `TITOMAIL_ADMIN_EMAIL` and `TITOMAIL_ADMIN_PASSWORD_FILE` instead. Then add the
   remaining DNS records shown under
   **Administration → Domains → DNS records** (see
   [DNS records](#dns-records)).

The image runs as a non-root user and keeps its data in the `/data`
volume. Certificates come from Let's Encrypt. The Compose file also makes
the container's file system read-only and drops all Linux capabilities, and
the image reports its health to Docker (see [Monitoring](#monitoring)).

There is a catch with IPv6. If the host accepts connections over IPv6 but
IPv6 isn't enabled for the container's network, Docker's userland proxy
forwards those connections. The server then sees the proxy's address
instead of the sender's, which breaks SPF checks. To avoid this, either:

- enable IPv6 for the network; or
- use `network_mode: host`, together with `user: root` and
  `cap_add: [NET_BIND_SERVICE, DAC_OVERRIDE]`. With host networking, only
  root can bind ports below 1024, and root needs `DAC_OVERRIDE` to use the
  files in `/data`, which belong to the image's unprivileged user.

### With the binary

```sh
make build
sudo setcap cap_net_bind_service=+ep bin/titomail   # bind ports < 1024 without root
bin/titomail serve \
  -hostname mail.example.com -data-dir /var/lib/titomail \
  -acme -acme-email you@example.com \
  -http-addr :80 -https-addr :443 \
  -smtp-addr :25 -submission-addr :587 -submissions-addr :465 \
  -imap-addr :143 -imaps-addr :993
```

The binary is static and has no runtime dependencies. Stop it with SIGTERM
or Ctrl-C; it shuts down gracefully.

### DNS records

For each mail domain, `titomail dns example.com` prints the records it
needs. So does **Administration → Domains → DNS records**, which also
checks what is currently published. For `example.com` served by
`mail.example.com`:

| Type   | Name                              | Value                                       |
|--------|-----------------------------------|---------------------------------------------|
| A/AAAA | `mail.example.com`                | the server's IP addresses                   |
| PTR    | the server's IP addresses         | `mail.example.com` (set at your provider)   |
| MX     | `example.com`                     | `10 mail.example.com.`                      |
| TXT    | `example.com`                     | `v=spf1 mx -all`                            |
| TXT    | `titomail._domainkey.example.com` | `v=DKIM1; k=rsa; p=...` (generated per domain) |
| TXT    | `_dmarc.example.com`              | `v=DMARC1; p=quarantine; adkim=r; aspf=r`   |
| CNAME  | `autoconfig.example.com`          | `mail.example.com.` (optional)              |
| SRV    | `_imaps._tcp.example.com`         | `0 1 993 mail.example.com.` (optional)      |
| SRV    | `_submissions._tcp.example.com`   | `0 1 465 mail.example.com.` (optional)      |

### TLS

- `-acme` obtains and renews certificates from Let's Encrypt. The HTTP
  listener must be reachable on port 80, or the HTTPS listener on port 443.
  `-acme-directory` selects another CA, such as the Let's Encrypt staging
  environment.
- `-tls-cert` and `-tls-key` use your own PEM files. The files are checked
  for changes at most every 30 seconds, so renewed certificates are used
  without a restart.

When `-https-addr` is set, plain HTTP redirects to HTTPS. Autoconfiguration,
`/healthz` and `/readyz` are still served over plain HTTP. Responses over
HTTPS carry a `Strict-Transport-Security` header.

### Sending through a relay

If outbound port 25 is blocked, or your IP address has a poor reputation,
send all outgoing mail through a smarthost:

```sh
-relay-host smtp.relay.example -relay-port 587 -relay-username user -relay-password-file /run/secrets/relay_password
```

`-relay-password-file` reads the password from a file, which keeps it out
of the process list and the container's environment. `-relay-password`
sets it directly. `-relay-tls` can be `starttls` (the default), `tls` or
`none`.

### Behind a reverse proxy

You can put the web interface behind nginx, Caddy or another proxy. If you
do:

- Set `-public-url` to the external URL.
- Set `-trust-proxy` so the client's address is taken from the last
  `X-Forwarded-For` entry and the scheme from `X-Forwarded-Proto`. Login
  throttling, logs and the audit log use this address. Only set it when
  clients can't reach the HTTP listener directly, or they can choose their
  own address.
- Cookies are marked `Secure` automatically when `-public-url` starts with
  `https://`. In other setups where the proxy terminates TLS, set
  `-secure-cookies`.
- Don't buffer `/api/events`, which is a server-sent event stream.

SMTP and IMAP must be exposed directly.

## Mail apps

TitoMail publishes these settings for apps that support automatic setup
(see [DNS records](#dns-records)). To set up an app manually:

|          | Server             | Port | Security           |
|----------|--------------------|------|--------------------|
| Incoming | `mail.example.com` | 993  | SSL/TLS (IMAP)     |
|          |                    | 143  | STARTTLS (IMAP)    |
| Outgoing | `mail.example.com` | 465  | SSL/TLS (SMTP)     |
|          |                    | 587  | STARTTLS (SMTP)    |

The username is your full email address. The password is an app password,
or your TitoMail password if two-factor authentication is off. App
passwords can be revoked one by one, and don't work in the web interface.

## Calendar apps

Calendars and contacts sync both ways with apps that support CalDAV and
CardDAV. Sign in with your email address and an app password, and use the
address `https://mail.example.com/dav/` if the app asks for one. HTTPS is
required, unless `-allow-insecure-auth` is set.

- Calendars are created and deleted in the web interface. Calendars that
  show only when someone is busy, holiday calendars and tasks don't sync.
- The server sends invitations, updates and answers, so apps don't need to.
- A contact without an email address, or with the address of another
  contact, is shown only in apps.

Other calendar apps can also show a TitoMail calendar without syncing:

- **Subscribe** (read-only): in the calendar's **Settings and sharing**,
  turn on the secret address, and add it in the other app (for example,
  "From URL" in Google Calendar or "New Calendar Subscription" in Apple
  Calendar). The address is based on `-public-url`. Anyone who has it can
  see every event in the calendar, so don't share it. **Reset** makes a new
  address and stops the old one from working.
- **Copy**: export the calendar as an `.ics` file and import it into the
  other app. You can also import `.ics` files into TitoMail.

Invitations are standard iCalendar email messages (iMIP), the format other
calendar apps use too. This hasn't been tried with other apps yet (see
[Project status](#project-status)).

## Moving from another server

`titomail import` copies the folders of a mailbox on another IMAP server
into a TitoMail account, without changing the other mailbox:

```sh
titomail import ada@example.org --host imap.gmail.com --username ada@gmail.com
```

It asks for the other account's password, or reads it from
`TITOMAIL_IMPORT_PASSWORD` or standard input. It can run while the server
is running.

- Folders, dates, and the read, starred, answered and forwarded state are
  kept. Gmail labels become labels.
- If distinct source folders normalize to the same destination folder, or
  Gmail labels normalize to the same destination label, the import stops
  before creating folders or importing messages rather than merging them.
  The deduplicated All Mail view and Gmail labels may share the archive.
- Running it again continues where it stopped and adds only new messages.
  Later changes to imported messages, such as reading them, aren't copied.
- Import checkpoints now distinguish server ports and preserve the username's
  case. Checkpoints created by older versions may not match, so upgrading
  during or after an import can cause previously imported messages to be
  imported again.
- `--oauth` signs in with an OAuth 2.0 access token, which you have to get
  yourself, for providers that don't accept passwords.
- `--tls` is `tls` (the default), `starttls` or `none` (unencrypted).
- Messages that are infected or larger than `-max-message-bytes` are
  skipped and listed. Set the same `TITOMAIL_*` variables as for the server.

## Spam and viruses

Incoming messages get points from content rules, from DNS blocklists (3
each, none by default) and from each user's own filter. At 5 points a
message goes to Spam. Administrators can change that number or turn scoring
off under **Administration → Spam & viruses**.

The user's filter learns when messages are reported, or moved into or out
of Spam. It becomes active after 10 spam and 10 good messages. **Learn from
my mail** under **Settings → Filters** teaches it from existing mail. Only
hashes of words are stored. Trusted senders, contacts and `Never Spam`
filters bypass the score.

To scan mail for viruses, run ClamAV's `clamd` and set `-clamd-addr`:

- Infected incoming mail is kept in a quarantine for 30 days, where
  administrators can deliver or delete it. Senders and recipients aren't
  told. Infected mail from your users is refused.
- When clamd can't be reached, mail is refused temporarily, unless
  `-virus-fail-open` is set.
- Set `StreamMaxLength` in `clamd.conf` to at least `-max-message-bytes`, or
  larger messages are never accepted.
- The connection isn't encrypted. Use a socket or a private network.

## Configuration

Every option can be set with a flag or with an environment variable. Flags
take precedence, and invalid values stop the server at startup.

| Flag | Environment variable | Default | Description |
|------|----------------------|---------|-------------|
| `-hostname` | `TITOMAIL_HOSTNAME` | system hostname | Public name of the mail server |
| `-data-dir` | `TITOMAIL_DATA_DIR` | `./data` | Database and certificate cache |
| `-public-url` | `TITOMAIL_PUBLIC_URL` | from hostname and port | External URL of the web interface |
| `-http-addr` | `TITOMAIL_HTTP_ADDR` | `:8080` | HTTP listen address (empty disables it) |
| `-https-addr` | `TITOMAIL_HTTPS_ADDR` | | HTTPS listen address (needs TLS) |
| `-smtp-addr` | `TITOMAIL_SMTP_ADDR` | `:2525` | Inbound SMTP (MX), normally `:25` |
| `-submission-addr` | `TITOMAIL_SUBMISSION_ADDR` | `:1587` | Submission with STARTTLS, normally `:587` |
| `-submissions-addr` | `TITOMAIL_SUBMISSIONS_ADDR` | | Submission over TLS, normally `:465` (needs TLS) |
| `-imap-addr` | `TITOMAIL_IMAP_ADDR` | `:1143` | IMAP with STARTTLS, normally `:143` |
| `-imaps-addr` | `TITOMAIL_IMAPS_ADDR` | | IMAP over TLS, normally `:993` (needs TLS) |
| `-tls-cert`, `-tls-key` | `TITOMAIL_TLS_CERT`, `TITOMAIL_TLS_KEY` | | PEM certificate and key |
| `-acme` | `TITOMAIL_ACME` | `false` | Get certificates from Let's Encrypt |
| `-acme-email` | `TITOMAIL_ACME_EMAIL` | | ACME account contact |
| `-acme-directory` | `TITOMAIL_ACME_DIRECTORY` | Let's Encrypt | ACME directory URL |
| `-allow-insecure-auth` | `TITOMAIL_ALLOW_INSECURE_AUTH` | `false` | Accept passwords without TLS (development only) |
| `-max-message-bytes` | `TITOMAIL_MAX_MESSAGE_BYTES` | 50 MiB | Largest accepted message |
| `-max-upload-bytes` | `TITOMAIL_MAX_UPLOAD_BYTES` | 25 MiB | Attachment limit when composing |
| `-relay-host`, `-relay-port` | `TITOMAIL_RELAY_HOST`, `TITOMAIL_RELAY_PORT` | port 587 | Send all outbound mail through this host |
| `-relay-username`, `-relay-password` | `TITOMAIL_RELAY_USERNAME`, `TITOMAIL_RELAY_PASSWORD` | | Relay credentials |
| `-relay-password-file` | `TITOMAIL_RELAY_PASSWORD_FILE` | | Read the relay password from a file |
| `-relay-tls` | `TITOMAIL_RELAY_TLS` | `starttls` | `starttls`, `tls` or `none` |
| `-outbound-port` | `TITOMAIL_OUTBOUND_PORT` | `25` | Port for direct delivery to MX hosts |
| `-outbound-tls` | `TITOMAIL_OUTBOUND_TLS` | `opportunistic` | TLS for direct delivery: `opportunistic`, `require` or `verify` |
| `-outbound-allow-private` | `TITOMAIL_OUTBOUND_ALLOW_PRIVATE` | `false` | Allow direct delivery to private, loopback and link-local addresses |
| `-disable-outbound` | `TITOMAIL_DISABLE_OUTBOUND` | `false` | Keep remote mail queued |
| `-queue-max-age` | `TITOMAIL_QUEUE_MAX_AGE` | `120h` | How long to retry before bouncing |
| `-inbound-auth-checks` | `TITOMAIL_INBOUND_AUTH_CHECKS` | `true` | Verify SPF, DKIM and DMARC |
| `-spam-blocklists` | `TITOMAIL_SPAM_BLOCKLISTS` | | DNS blocklists that add spam points, separated by commas |
| `-clamd-addr` | `TITOMAIL_CLAMD_ADDR` | | ClamAV daemon that scans mail: `unix:/path` or `host:port` |
| `-virus-fail-open` | `TITOMAIL_VIRUS_FAIL_OPEN` | `false` | Accept mail without a scan when clamd can't be reached |
| `-spam-ai-endpoint` | `TITOMAIL_SPAM_AI_ENDPOINT` | | Opt in to an OpenAI-compatible AI spam classifier |
| `-spam-ai-model` | `TITOMAIL_SPAM_AI_MODEL` | | Model name required when an AI endpoint is configured |
| `-spam-ai-api-key` | `TITOMAIL_SPAM_AI_API_KEY` | | API key (prefer the file option below) |
| `-spam-ai-api-key-file` | `TITOMAIL_SPAM_AI_API_KEY_FILE` | | Read the AI provider API key from a file |
| `-admin-email`, `-admin-password` | `TITOMAIL_ADMIN_EMAIL`, `TITOMAIL_ADMIN_PASSWORD` | | Create this administrator on first start |
| `-admin-password-file` | `TITOMAIL_ADMIN_PASSWORD_FILE` | | Read the administrator password from a file |
| `-secure-cookies` | `TITOMAIL_SECURE_COOKIES` | `false` | Always mark cookies Secure (automatic with `-https-addr` or an `https://` public URL) |
| `-trust-proxy` | `TITOMAIL_TRUST_PROXY` | `false` | Trust `X-Forwarded-*` headers |
| `-session-lifetime` | `TITOMAIL_SESSION_LIFETIME` | `720h` | Longest a web sign-in lasts |
| `-session-idle-timeout` | `TITOMAIL_SESSION_IDLE_TIMEOUT` | `0` | Sign out web sessions unused for this long (`0`: only the lifetime applies) |
| `-audit-retention` | `TITOMAIL_AUDIT_RETENTION` | `8760h` | How long to keep audit log entries (`0`: forever) |
| `-log-level` | `TITOMAIL_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `-log-format` | `TITOMAIL_LOG_FORMAT` | `text` | `text` or `json` |

Notes:

- The `-*-password-file` and `-spam-ai-api-key-file` options read a secret
  from a file, such as a Docker or Kubernetes secret, keeping it out of the
  environment and process list. A final newline is ignored. A file option
  can't be combined with its matching value option.
- AI spam detection is disabled unless `-spam-ai-endpoint` and
  `-spam-ai-model` are configured. The endpoint must use HTTPS, except for
  localhost or a loopback IP (for a local model server). For example:

  ```sh
  export TITOMAIL_SPAM_AI_ENDPOINT=http://127.0.0.1:11434/v1/chat/completions
  export TITOMAIL_SPAM_AI_MODEL=your-local-model
  ```

  When enabled, inbound SMTP mail is classified before delivery. Only the
  sender address, subject and up to 5,000 characters of plain-text body are
  sent; raw headers and attachments are not. Configure only a provider you
  trust with this data. Classification is skipped when every recipient
  already trusts or blocks the sender, has the sender in contacts, or has
  a matching `Never Spam` filter. A message is automatically treated as
  spam only when the model returns a spam verdict with at least 95%
  confidence. Classifier errors (after at most 3 seconds) and
  lower-confidence verdicts do not move mail to Junk. Model judgments can
  be wrong, so check the Junk folder. Trusted senders, contacts, and
  `Never Spam` filters continue to override spam routing.
- For interactive CLI commands, prefer the password prompt or standard
  input over `TITOMAIL_PASSWORD`; environment variables may be visible to
  other processes running under the same account.
- `-outbound-tls` applies to delivery straight to MX hosts, not to the
  relay:
  - `opportunistic` encrypts when the receiving server offers STARTTLS,
    without checking its certificate, and otherwise sends in plain text,
    as most mail servers do.
  - `require` refuses to deliver without encryption.
  - `verify` also requires a certificate that is valid for the MX host
    name. Set `TITOMAIL_OUTBOUND_TLS=verify` when verified TLS is required;
    many mail servers don't have a valid certificate, so mail to them won't
    be delivered.
- Direct delivery is refused when an MX host has only private, loopback or
  link-local addresses, so that DNS records can't point the server at
  internal services. Such mail is retried and eventually bounced.
  `-outbound-allow-private` turns this off for test and internal networks.
- Vacation and out-of-office replies only go to senders that passed SPF
  or DKIM. Calendar invitations, answers and cancellations in incoming mail
  are only applied when the From address passed DMARC. With
  `-inbound-auth-checks=false`, every sender counts as verified.
- `-session-idle-timeout` must be at least `5m` and at most
  `-session-lifetime`.

## Administration

Administrators manage domains, users, aliases (including catch-all
`@example.com` aliases) and the outbound queue in the web interface under
**Administration** in the account menu. The same basics are available from
the command line:

```sh
titomail domain add example.org                          # also prints its DNS records
titomail domain list
titomail dns example.org
titomail user add ada@example.org --admin --name "Ada"   # password from TITOMAIL_PASSWORD, stdin or a prompt
titomail user passwd ada@example.org
titomail user reset-2fa ada@example.org                  # turn off two-factor authentication
titomail user list
titomail import ada@example.org --host imap.example.net  # see "Moving from another server"
titomail backup /backups/titomail.db                     # see "Backups"
titomail healthcheck                                     # see "Monitoring"
titomail version
```

Notes:

- The `domain`, `user`, `dns` and `backup` commands accept `--data-dir`
  (or `TITOMAIL_DATA_DIR`). The directory must already exist.
- Add a domain before creating users in it.
- The commands work while the server is running, and changes take effect
  immediately. Changes and backups made with them are recorded in the
  audit log.

### Audit log

**Administration → Audit log** lists who did what, when and from which
address:

- sign-ins and sign-outs in the web interface;
- failed sign-ins to existing accounts, from the web interface, IMAP and
  SMTP (attempts on unknown addresses are only written to the server log,
  so that guessing addresses can't fill the audit log);
- password changes and ended sessions;
- changes to users, domains, aliases and the mail queue;
- changes and backups made with the `titomail` commands.

You can search the log, for example for an address or `failed`. Entries
are deleted after `-audit-retention` (a year by default).

### Two-factor authentication

Users turn it on under **Settings → Account** with an authenticator app,
and get 10 recovery codes that each work once. Mail, calendar and contacts
apps then need an app password. If someone loses the device and the codes,
an administrator can turn it off for them.

Changing or resetting a password, or disabling the account, revokes its app
passwords. A password reset doesn't turn off two-factor authentication.

### Signed-in sessions

**Settings → Account** lists the browsers where you're signed in to
webmail, so you can sign out one or all of the others. Administrators can
sign a user out of every browser with the sign-out button under
**Administration → Users**.

Signing out doesn't affect mail apps. They are disconnected when the
password is changed or reset, or when the account is disabled or deleted:
open IMAP connections are closed and SMTP connections can't send any more
mail. This happens immediately for changes in the web interface and within
30 seconds for changes made with the `titomail` commands.

### Backups

`titomail backup <file>` writes a consistent copy of the database while
the server is running. The file must not exist yet, and it is created
readable only by its owner. Keep backups private: the database holds
password hashes, two-factor secrets and the domains' DKIM private keys. With Docker Compose,
write the copy to the data volume and then copy it out:

```sh
f=backup-$(date +%F).db
docker compose exec titomail /usr/local/bin/titomail backup /data/$f
docker compose cp titomail:/data/$f .
```

The copy also stays in the volume.

To restore, stop the server, delete `titomail.db-wal` and `titomail.db-shm`
from the data directory if they exist, and replace `titomail.db` with the
backup. TLS certificates from Let's Encrypt are not part of the backup;
they are obtained again.

### Monitoring

- `/healthz` answers `ok` while the process is running.
- `/readyz` answers `ok` when the server can serve requests, and 503 while
  it shuts down or when the database is unavailable. Use it for load
  balancer and orchestrator checks.
- `titomail healthcheck` checks `/readyz` on the local HTTP listener
  (`TITOMAIL_HTTP_ADDR`; `--url` overrides it) and exits with status 1 if
  the server isn't ready. The Docker image uses it as its `HEALTHCHECK`.
- Logs go to standard error. `-log-format json` writes one JSON object per
  line for log collectors.
- Metrics and external error tracking are not built in. Use structured
  logs and the health endpoints; the project has not yet been validated in
  production.

## Security

- Passwords are stored as bcrypt hashes. Sign-in attempts are throttled by
  client network and by account, for the web interface, IMAP, SMTP and DAV
  alike. DAV requests wait for concurrent checks to finish when limiter slots
  are full, rather than treating those pending checks as failed logins.
- Two-factor codes work once, and wrong codes are limited to 10 an hour for
  an account. Recovery codes and app passwords are stored only as hashes.
  The authenticator secret is stored readable in the database.
- Web sessions use `HttpOnly`, `SameSite` cookies and CSRF tokens. Only a
  hash of each session token is stored.
- HTML email is sanitized and shown in a sandboxed frame. Attachments are
  served with a restrictive `Content-Security-Policy`, and HTML attachments
  are downloaded instead of displayed.
- Mail apps must use TLS to send passwords, unless `-allow-insecure-auth`
  is set. Sent messages must have a `From` address (and `Sender`, if
  present) that is the account's own address or one of its aliases.
- The database and backups are readable only by the server's user.
- Calendar invitations, answers and cancellations change the calendar only
  when their From address passed DMARC (or is a user of the server), so
  that nobody can change a meeting by pretending to be its organizer or a
  guest. Those delivered to Spam or Trash are never applied. An invitation
  that wasn't applied can still be added from its message, except in Spam.
- Secure messages are encrypted with AES-256-GCM. The key is derived from
  the password with Argon2id and from the link's random 256-bit token,
  which is only in the recipients' email. The server stores neither the
  password nor the token, only a hash of the token. Wrong passwords are
  throttled by client network and by message, and a message is deleted
  after 10 wrong passwords. Expired messages are deleted.
- A calendar's secret address is a random 32-character token. It stops
  working when it is reset or turned off, or when the account is
  disabled.

To report a vulnerability, see [SECURITY.md](SECURITY.md).

## Development

```sh
make          # build the web interface and bin/titomail
make test     # go vet and Go tests (unit and integration) with the race detector
make e2e      # Playwright end-to-end tests; screenshots go to e2e/screenshots
make screenshots  # copy the README and project page screenshots from e2e/screenshots to docs/
make run      # local development server
make docker   # build the container image
```

Notes:

- For `make e2e`, install a browser first with
  `cd e2e && npm ci && npx playwright install chromium`. Or set
  `PW_CHANNEL=chrome` to use an installed Google Chrome.
- For live reloading of the web interface, run `npm run dev` in `web/`
  while a server is running on port 8080. Vite proxies API requests to
  `TITOMAIL_BACKEND` (default `http://localhost:8080`).
- The `security` workflow scans Go code with `govulncheck` and the web
  interface's dependencies with `npm audit`, and runs CodeQL. It runs on
  pull requests, on pushes to `main` and weekly. Dependabot proposes
  dependency updates.
- The `pages` workflow publishes `docs/` (the project page) and the demo
  to GitHub Pages when `docs/` or `web/` changes on `main`. After changing
  the web interface, run `make e2e` and `make screenshots` to update its
  screenshots and the README's.
- The demo is the web interface built with `npm run build:demo` in `web/`.
  In that mode `web/src/demo` answers the API requests in the browser from
  sample data, so a new API endpoint needs a route in
  `web/src/demo/server.ts`. Try it locally with
  `npm run build:demo && npx vite preview --mode demo`.
- The workflows build with the Go release named on the `toolchain` line of
  `go.mod`. Keep it on the latest patch release: `govulncheck` reports
  vulnerabilities in the standard library of older releases.

Code layout:

| Path | Contents |
|------|----------|
| `cmd/titomail` | Command-line entry point and administration commands |
| `internal/server` | Wires the services together, TLS and ACME |
| `internal/config` | Flags, environment variables and validation |
| `internal/auth` | Password checks with brute-force throttling |
| `internal/smtpd` | SMTP for MX and submission, and SPF/DKIM/DMARC checks |
| `internal/delivery` | Local delivery, filters, vacation replies, calendar invitations and answers, and the outbound queue with DKIM, retries and bounces |
| `internal/imapd` | IMAP server |
| `internal/api` | JSON API, live events, autoconfiguration and static files |
| `internal/events` | Sends mailbox changes to connected web clients |
| `internal/store` | SQLite storage, search, threading, and calendars and their sharing |
| `internal/ical` | iCalendar reading and writing, repeat rules and time zones |
| `internal/holidays` | Public holidays of the supported countries |
| `internal/email` | MIME parsing, message building and HTML sanitizing |
| `web` | React and TypeScript web interface |
| `web/src/demo` | Sample data and an in-browser API for the demo |
| `e2e` | Playwright tests |
| `docs` | Project page published to GitHub Pages, and the screenshots |

## Project status

TitoMail is new and has not been used in production yet. What has been
tested:

- Go unit tests, and integration tests that run the whole server.
  - The integration tests deliver mail over SMTP, submission and the
    outbound queue to a fake remote server, including DKIM signing and
    verification.
  - They read mail over IMAP and the web API, and use TLS with test
    certificates.
- Playwright end-to-end tests of the web interface in Chrome, on desktop
  and phone sizes. They include meetings between users of the same server:
  invitations, answers, sharing and out of office.
- CalDAV with the python-caldav library, and CardDAV with the project's own
  tests.
- Virus scanning with a real ClamAV daemon, but only with a test signature.
- Importing from another TitoMail server.
- The Docker image with the restrictions from `docker-compose.yml`:
  building, starting, the health check, backups, and basic SMTP, IMAP and
  HTTP responses.

Not tested yet:

- Exchanging mail with real providers such as Gmail and Outlook.com.
- Importing from Gmail, Outlook.com or other mail servers.
- Syncing with calendar and contacts apps on phones and computers.
- Real DNS blocklists, and how well spam scoring works on real mail.
- Obtaining certificates from Let's Encrypt.
- Using real mail apps such as Thunderbird, Apple Mail and Outlook.
- Exchanging invitations with other calendar apps, such as Google
  Calendar, Outlook and Apple Calendar, and subscribing to a secret
  address from them.

## Releases

There are no published releases yet. `make build` embeds the version from
the latest Git tag (or commit when there is no tag), and the build uses
`-trimpath`. Record user-facing changes in [CHANGELOG.md](CHANGELOG.md)
before creating a version tag. Release automation, signed artifacts and
an SBOM are not yet provided.

Reports and fixes are welcome.

## Limitations

- There is no POP3, JMAP, Exchange ActiveSync or single sign-on, and there
  are no passkeys or security keys (WebAuthn).
- The spam rules are simple, and the server keeps no sender reputation of
  its own. Virus scanning needs a separate ClamAV daemon.
- Mailboxes are imported from the command line only, without contacts and
  calendars.
- There is no snooze or follow-up reminder, no shared mailbox, and no
  support for MTA-STS, DANE, TLS-RPT or DMARC aggregate reports.
- Calendar:
  - calendars can only be shared with users of the same server, and they
    aren't told by email;
  - deleting a calendar doesn't send cancellations to the guests of its
    meetings;
  - an answer to one occurrence of a repeating meeting is only recorded
    if that occurrence was changed;
  - changing "this and following events" of a repeating event undoes the
    changes made to single occurrences from that one on;
  - out of office only declines invitations to meetings that don't
    repeat;
  - holiday calendars have the main nationwide holidays, not those of
    states, provinces or regions, nor holidays that follow a lunar calendar
    (such as Eid).
- Secure messages are not end-to-end encrypted: the server decrypts them
  when the right password is entered, and your copy in Sent is not
  encrypted. The subject and the recipients are visible in the
  notification email, and replies by email are not encrypted. There is no
  OpenPGP or S/MIME support.
- It runs on a single server with SQLite. It is meant for individuals,
  families and small organizations.
- Deliverability to large providers depends on your IP address's
  reputation, reverse DNS and correct SPF, DKIM and DMARC records.

## License

[GNU Affero General Public License v3.0](LICENSE)
