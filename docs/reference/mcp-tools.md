# MCP tools

What an agent gets from `gosite mcp` and from `/mcp`. Setup: [mcp-operator.md](../guides/mcp-operator.md).

**Code:** `internal/mcpserver` · **Protocol:** 2024-11-05 to 2026-07-28, official Go SDK

## Reading

| Tool | Answers | Scope |
|---|---|---|
| `server_overview` | Is everything OK? Problems grouped by cause, resources, what this connection may do | `websites:read`; resources need `system:read` |
| `list_sites` | Which websites are there, which certificates expire within N days | `websites:read` |
| `get_site` | One website, on request with its config and history | `websites:read` |
| `diagnose_site` | Why does this website fail? | `websites:read`; recent errors need `logs:read`, container state needs `docker:read` |
| `search_logs` | Which pages, clients, or messages, listed or counted | `logs:read` |
| `traffic_summary` | Which website has the most requests or errors | `metrics:read` |
| `list_containers`, `container_logs` | Docker state and output | `docker:read` |
| `list_cron_jobs` | Jobs and whether they worked | `cron:read` |
| `read_guide` | The skill text, for clients without skills | none |

## Changing

| Tool | Does | Scope |
|---|---|---|
| `create_site` | Adds a proxy or static website | `websites:write` |
| `update_site` | Changes upstream, folder, domain, or type; enables or disables | `websites:write` |
| `edit_site_config` | Replaces exact pieces of the nginx config | `websites:write` and `nginx:manage` |
| `restore_site_config` | Undoes a change or brings back a deleted website | `websites:write` |
| `delete_site` | Removes the config, keeps the files | `websites:write` |
| `issue_certificate` | Runs certbot | `ssl:write` |
| `reload_nginx` | Tests, then reloads | `nginx:manage` |
| `restart_container` | Restarts one container, never GoSite itself | `docker:manage` |

An agent sees only the tools its token allows. `gosite mcp` without a token has all reading tools, and the others with `--allow-changes`.

## How a change works

```mermaid
sequenceDiagram
  participant A as Agent
  participant G as GoSite
  A->>G: update_site {site, upstream}
  G->>G: build the new config, nginx -t on a copy
  G-->>A: diff + confirm code, nothing changed
  A->>G: the same call + confirm
  G->>G: same checks again, code must still fit
  G->>G: save old version, write, reload, audit log
  G-->>A: result and how to undo it
```

The code is a hash of the tool, its arguments, and the config before and after. The server remembers nothing between calls.

## What comes back

- One compact JSON document. Configs, diffs, and output follow as plain text.
- Lists are paged, at most 100 rows. Text stops at 24 KB, lines at 500 characters. A log search reads the last 8 MB.
- An error starts with a code such as `NOT_FOUND`, says what is wrong, and names the tool that helps.
- Secrets are replaced by `[redacted]` in everything. An edit that contains the marker is refused.
- Answers that quote logs start with a note that the text is data.
- Each tool carries the hints `readOnlyHint` and `destructiveHint`, which clients use to decide when to ask you.

## The skill

`internal/mcpserver/skill/gosite` is the only copy. It is served through the MCP extension `io.modelcontextprotocol/skills` (`skills/list`, `skills/get`, files with SHA-256 digests), as resources under `skill://gosite/`, by `read_guide`, and by `gosite skill export`. A test checks that it names only tools that exist.

## HTTP details

`POST /mcp`, stateless streamable HTTP with JSON answers. `Authorization: Bearer gs_pat_...` or `X-Gosite-Access-Token`. The token is checked on every request, so revoking it works at once. Requests from web pages of other origins are refused, bodies stop at 1 MB.

## The `gosite/mcp` plugin

The plugin is the switch for `/mcp` and the page that manages tokens. The server itself is part of GoSite. Disabling the plugin suspends its tokens. Its manifest limits which scopes a token can have; see [plugin-permissions.md](./plugin-permissions.md).
