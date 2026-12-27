# Command line

**Status:** Implemented

`gosite` manages websites, nginx, certificates, and cron jobs from a shell inside the container. It uses the same code, locks, and checks as the panel, so a change made here shows up in the panel at once and the other way round. It works with the panel server up or down.

```bash
docker exec gosite gosite site list
docker exec gosite gosite site create shop.example.com --proxy http://shop:3000
docker exec gosite gosite ssl issue shop.example.com
```

`gosite help` lists every command. `gosite help site create` explains one.

## Rules for scripts and agents

- Add `--json` to get one JSON document on standard output. Progress, such as certbot's output, goes to standard error.
- Nothing ever asks a question. A step that cannot be undone needs a flag instead (`site delete --files` needs `--yes`).
- Commands that change something accept `--dry-run`. It runs every check, `nginx -t` included, and shows the diff.
- `gosite help --json` returns the whole command list with flags and exit codes.
- Do not edit `/storage/db.sqlite`. Editing files in `site.d` by hand is fine: gosite reads them every time and keeps no copy.

```json
{ "ok": true, "data": { "site": { "domain": "shop.example.com" }, "changed": true, "reloaded": true }, "warnings": [] }
{ "ok": false, "error": { "code": "NGINX_TEST_FAILED", "message": "...", "hint": "...", "exit_code": 6 } }
```

| Exit code | Meaning |
|-----------|---------|
| 0 | Done |
| 1 | Failed for another reason, or `doctor` found an error |
| 2 | Wrong usage |
| 3 | Not found |
| 4 | A value was rejected |
| 5 | Conflict: already exists, another change is running, the file changed meanwhile, or the config was edited by hand |
| 6 | nginx refused the config. Nothing was changed |
| 7 | Not root, or not inside the container |

`SITE` can be a domain, an alias, a config file name, or the numeric id.

## Look around

```bash
gosite status                 # versions, nginx state, number of sites
gosite doctor                 # broken configs, expired certificates, dead upstreams, leftovers
gosite site diagnose shop.example.com --path /cart   # why it fails: config, upstream, certificate, one request
gosite site show shop.example.com
gosite site logs shop.example.com --error --lines 50
gosite site logs shop.example.com --status 5xx --since 24h --group-by path   # which pages fail
gosite traffic --sort errors                                                 # which site fails most
```

`doctor` only reads. It exits with 1 when something is broken and 0 when it only has warnings.

## Change a site

```bash
gosite site create docs.example.com --root docs    # folder inside the web root
gosite site update shop.example.com --proxy http://shop:4000
gosite site update shop.example.com --domain store.example.com --dry-run
gosite site disable shop.example.com
gosite site delete shop.example.com                # keeps the files and a config backup
gosite site restore shop.example.com --enable
```

`site update` replaces single values inside the existing config, so comments and your own directives stay. Changing `--type` writes a new config from the template. If the config was edited by hand, that needs `--force`.

## Edit the nginx config

```bash
gosite site config get shop.example.com --json     # config and hash
gosite site config set shop.example.com --file new.conf --if-match HASH
cat new.conf | gosite site config set shop.example.com --file -
gosite site config backups shop.example.com
gosite site restore shop.example.com --backup NAME
```

A new config is tested together with every other enabled site, on a copy. Only when the test passes are the files replaced and nginx reloaded. If the reload fails, for example because a port is taken, the old files come back. With `--if-match` the command stops with exit code 5 when someone else changed the file after you read it.

`gosite nginx config get|set global|default` does the same for `nginx.conf` and the default server.

## Automatic repair

The panel comments out directives that nginx rejects. The command line does not, because a script should see the error. Ask for it with `site enable --repair` or `gosite nginx repair`. See [nginx-repair.md](../operations/nginx-repair.md).

## Certificates

```bash
gosite ssl list --expiring 30
gosite ssl issue shop.example.com --staging        # try it against the test environment first
gosite ssl issue shop.example.com --all-names      # include the aliases
gosite ssl import shop.example.com --cert fullchain.pem --key privkey.pem
```

Imported certificates are stored in `/storage/webconfig/ssl/manual/{domain}/`. No command prints a private key.

## Cron

```bash
gosite cron add --name backup --every day --command '/storage/backup.sh'
gosite cron run 3
```

Schedules run only while the panel server is up. `cron run` works either way.

## AI agents

```bash
gosite skill show                          # the guide written for agents
gosite skill export | tar -xC ~/.agents/skills
gosite mcp                                 # the same actions as MCP tools, read-only
```

An agent with a shell on this server needs only the command line and the skill. For agents without one, or with limited rights, see [mcp-operator.md](./mcp-operator.md).

## Who can run it

Root inside the container. Every change is written to the audit log as user `cli`, visible under **Logs** in the panel.

Plugins run inside the server. When it is up, the command line passes their hooks on through `/run/gosite/gosite.sock`, which only root can open. When it is down, the change still goes through and the output has a warning if an enabled plugin missed an event.

| Variable | Default | Use |
|----------|---------|-----|
| `GOSITE_SOCKET` | `/run/gosite/gosite.sock` | Socket between the command line and the server |

A shell started without the container's environment misses settings such as `WEB_PATH`. `gosite status` shows the web root in use.
