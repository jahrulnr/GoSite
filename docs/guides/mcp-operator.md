# Connect an AI agent (MCP)

GoSite is an MCP server. An agent such as Claude Code, Cursor, or Codex can find out why a website returns 502, see which certificates expire, search logs, and, if you allow it, add a proxy or undo a change. The tools are listed in [mcp-tools.md](../reference/mcp-tools.md).

There are two ways in. Both offer the same tools.

| | Over SSH | Over HTTP |
|---|---|---|
| Address | `gosite mcp` inside the container | `https://PANEL/mcp` |
| Access | whoever may run `docker exec` | a token from the panel |
| Default | read-only | the scopes you tick |
| Needs | SSH access to the server | the `gosite/mcp` plugin enabled and a certificate that the agent's computer trusts |
| Fits | your own server, a few agents | several people or agents, limited rights, no SSH |

## Over SSH

Nothing to set up on the server. Use this command as a local (stdio) MCP server:

```bash
ssh USER@SERVER docker exec -i gosite gosite mcp
```

On the server itself, leave out the `ssh` part. For Claude Code:

```bash
claude mcp add gosite -- ssh USER@SERVER docker exec -i gosite gosite mcp
```

For Codex, in `~/.codex/config.toml`:

```toml
[mcp_servers.gosite]
command = "ssh"
args = ["USER@SERVER", "docker", "exec", "-i", "gosite", "gosite", "mcp"]
```

For clients configured with JSON:

```json
{
  "mcpServers": {
    "gosite": {
      "command": "ssh",
      "args": ["USER@SERVER", "docker", "exec", "-i", "gosite", "gosite", "mcp"]
    }
  }
}
```

SSH must log in with a key, because nobody can type a password there. Add `--allow-changes` at the end to offer the tools that change the server.

## Over HTTP

1. In the panel, open **Plugins** and enable **GoSite MCP**.
2. Open **MCP Integration** and choose **Generate token**. Pick the scopes. Only reading is ticked at first.
3. Copy the text for your client. The token is shown once.

What the page gives you, for reference:

```bash
claude mcp add --transport http gosite https://PANEL/mcp --header "Authorization: Bearer gs_pat_..."
```

```toml
# Codex, ~/.codex/config.toml
[mcp_servers.gosite]
url = "https://PANEL/mcp"
http_headers = { Authorization = "Bearer gs_pat_..." }
```

```json
{
  "mcpServers": {
    "gosite": {
      "url": "https://PANEL/mcp",
      "headers": { "Authorization": "Bearer gs_pat_..." }
    }
  }
}
```

The last one is for Cursor (`~/.cursor/mcp.json`). In a Claude Code `.mcp.json`, add `"type": "http"`.

The panel starts with a self-signed certificate, which agents refuse. Put the panel behind a domain with a real certificate, or use SSH.

`/mcp` does not ask for the panel's basic auth (`AUTH_ENABLE`), because that uses the same header as the token. Without a valid token it answers 401.

## The skill

A skill is a short guide that an agent loads when a task matches: which tool answers which question, how changes work, what a 502 can mean. GoSite brings one along, so an agent does not search documentation first.

| Agent | What to do |
|---|---|
| Claude Code 2.1.353 or newer, VS Code with Copilot 1.147 or newer | Nothing. They load it from the server and ask you once. |
| opencode 2.6 or newer, Kiro | Nothing. |
| Codex, Cursor, others that read skills from files | One command, below. |
| Agents without skills | Nothing. The `read_guide` tool returns the same text. |

```bash
mkdir -p ~/.agents/skills
ssh USER@SERVER docker exec gosite gosite skill export | tar -xC ~/.agents/skills
```

For Claude Code without MCP, use `~/.claude/skills` instead. Run it again after an update of GoSite.

## Changes and safety

- **Nothing changes on the first call.** A tool that changes something answers with a diff and a code. Only the same call with that code makes the change. If the config changed in between, the code no longer fits.
- **nginx tests first.** A config it rejects is never used, and the old version is kept. `restore_site_config` brings it back.
- **Everything is recorded.** Changes appear in the audit log as `mcp` or `mcp:LABEL` of the token.
- **Secrets stay on the server.** Passwords, tokens, and keys in configs, logs, and cron commands show as `[redacted]`. This works on patterns, so treat it as a safety net.
- **Logs are written by strangers.** Anyone can put text into your access log by visiting a page. Tools mark such text as data and remove hidden characters, but a model can still be fooled. Use one token for reading logs and another one for changes, and keep your agent's own permission prompt on for tools that change something.

## Command line or MCP?

If the agent has a shell on the server, the [command line](./cli.md) is enough and also covers cron jobs, the global nginx config, and deleting files. MCP helps when there is no shell, when an agent should only read or only do some things, when several people share a server, and for log and traffic questions, which it counts on the server.

## Problems

| What you see | Reason |
|---|---|
| 401 | The token is wrong, revoked, or expired, or the plugin is disabled |
| A tool is missing | Its scope is not on the token. `server_overview` lists what is missing. New scopes such as `logs:read` need plugin version 0.3.0, see [the upgrade note](../operations/upgrade-mcp.md) |
| Certificate or TLS error | The panel's certificate is self-signed |
| 403 "cross-origin request" | The request came from a web page. Only programs may connect |
| `gosite mcp` prints nothing | That is right. It waits for a client on standard input |

## Related

- [mcp-tools.md](../reference/mcp-tools.md)
- [integration-tokens.md](../reference/integration-tokens.md)
- [plugin-integration-auth.md](../architecture/plugin-integration-auth.md)
