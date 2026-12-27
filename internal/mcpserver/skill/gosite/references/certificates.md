# Certificates

`list_sites` with `cert_expires_within_days` lists the soonest first. `cert: self-signed placeholder` is what a new site starts with; browsers warn about it.

## Get or renew one

1. The domain's DNS must point to this server and port 80 must be reachable from the internet. Ask the user when you cannot tell.
2. `issue_certificate` with `site`. Add `include_aliases: true` only when every alias has DNS too, because one missing name fails the whole request.
3. When unsure, try `staging: true` first. Let's Encrypt allows 5 failed tries per hour for a name. Run it again without staging for the real one.
4. An answer with `running: true` means certbot needs more time. Look again with `get_site` after a minute.

The default cron job renews certificates daily, from 30 days before the end. So a Let's Encrypt certificate with fewer than 20 days left means that renewal fails; `issue_certificate` shows why. A certificate with the note `imported by hand` is never renewed: the user brings a new one, or you switch to Let's Encrypt with `issue_certificate`.

## When certbot fails

- "DNS problem: NXDOMAIN" or "no valid A records": DNS is missing. The user fixes that at the domain provider.
- "Timeout during connect" or "Connection refused": port 80 is closed, or DNS points to another machine.
- "Invalid response ... 404" or "403": another proxy or a CDN answers in front of this server.
- "too many failed authorizations" or "too many certificates": wait. Trying again makes it longer.

A certificate from elsewhere is imported on the server with `gosite ssl import SITE --cert FILE --key FILE`. Never ask for a private key in the chat.
