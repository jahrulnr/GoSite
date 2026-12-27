# Upgrade: the MCP server is part of GoSite

**Status:** Implemented

Until now, an agent had to run a separate program that called the panel's API, and the panel suggested `npx -y @gosite/mcp` for it. That package was never published by this project. Do not run that command. Remove it from your agent's configuration.

GoSite now answers agents itself, at `/mcp` and with `gosite mcp`. See [mcp-operator.md](../guides/mcp-operator.md).

## Steps

1. Start the new image.
2. Choose a way in from the guide and replace the old entry in your agent's configuration.
3. Only if you use HTTP and want agents to search logs, see traffic, or issue certificates: open **Plugins**, switch **GoSite MCP** to version 0.3.0, and add `logs:read`, `metrics:read`, or `ssl:write` to a token. An enabled 0.2.0 stays enabled and keeps working without these.

Tokens keep the scopes they have. None gets a new one by itself.

## What else changed

| Before | Now |
|---|---|
| Six tools named after API areas, such as `websites` and `jobs` | Tools named after the question or task, listed in [mcp-tools.md](../reference/mcp-tools.md) |
| `POST /nginx/test` with a config accepted `nginx:read` | It needs `nginx:manage`. An empty body tests the config in use and needs `nginx:read` |
| `POST /websites/{id}/nginx-config/test` accepted `websites:read` | It needs `websites:write` and `nginx:manage` |
| `PUT /websites/{id}/nginx-config` accepted `websites:write` | It needs `nginx:manage` as well |
| The database viewer returned every column of `users` | Password columns show `[hidden]` |
| Container actions refused names with `_` or `.` | They work |

The scope changes apply to integration tokens. People who are signed in to the panel notice nothing. A script that sends whole configs with a token needs `nginx:manage` on it.

## Going back

An older image ignores `/mcp`. Tokens that hold a new scope keep working there for everything else.
