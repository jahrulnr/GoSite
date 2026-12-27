/** Ways to connect an AI agent to this server, as text to copy. */
export type McpClient = { id: string; label: string; where: string; text: string };

/** Clients that reach the panel over HTTP with a token. */
export function httpClients(origin: string, token: string): McpClient[] {
  const url = `${origin}/mcp`;
  const headers = { Authorization: `Bearer ${token}` };
  const json = (value: unknown) => JSON.stringify(value, null, 2);
  return [
    {
      id: 'claude',
      label: 'Claude Code',
      where: 'Run once in a terminal',
      text: `claude mcp add --transport http gosite ${url} --header "Authorization: Bearer ${token}"`,
    },
    {
      id: 'cursor',
      label: 'Cursor',
      where: 'Add to ~/.cursor/mcp.json',
      text: json({ mcpServers: { gosite: { url, headers } } }),
    },
    {
      id: 'codex',
      label: 'Codex',
      where: 'Add to ~/.codex/config.toml',
      text: `[mcp_servers.gosite]\nurl = "${url}"\nhttp_headers = { Authorization = "Bearer ${token}" }`,
    },
    {
      id: 'opencode',
      label: 'opencode',
      where: 'Add to opencode.jsonc',
      text: json({ mcp: { servers: { gosite: { type: 'remote', url, oauth: false, headers } } } }),
    },
    {
      id: 'other',
      label: 'Other',
      where: 'Any client that speaks streamable HTTP',
      text: `URL: ${url}\nHeader: Authorization: Bearer ${token}`,
    },
  ];
}

/** The same tools over SSH. Needs no token and no trusted certificate. */
export const SSH_COMMAND = 'ssh USER@SERVER docker exec -i gosite gosite mcp';

/** Copies the guide for agents that read skills from files. */
export const SKILL_COMMAND =
  'mkdir -p ~/.agents/skills && ssh USER@SERVER docker exec gosite gosite skill export | tar -xC ~/.agents/skills';

/**
 * Logs hold text written by strangers. An agent that reads them and may also
 * change the server can be talked into a change by that text.
 */
export function mixesLogsAndChanges(scopes: string[]): boolean {
  const readsOutput = scopes.some((s) => s === 'logs:read' || s === 'docker:read');
  return readsOutput && scopes.some((s) => s.endsWith(':write') || s.endsWith(':manage'));
}
