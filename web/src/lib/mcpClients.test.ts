import { describe, expect, it } from 'vitest';
import { httpClients, mixesLogsAndChanges } from './mcpClients';

describe('httpClients', () => {
  const clients = httpClients('https://panel.example:8080', 'gs_pat_x');

  it('gives every client the endpoint and the token', () => {
    for (const c of clients) {
      expect(c.text).toContain('https://panel.example:8080/mcp');
      expect(c.text).toContain('Bearer gs_pat_x');
      expect(c.text).not.toContain('npx');
    }
  });

  it('writes valid JSON for clients configured with JSON', () => {
    const text = (id: string) => JSON.parse(clients.find((c) => c.id === id)!.text);
    expect(text('cursor').mcpServers.gosite.headers.Authorization).toBe('Bearer gs_pat_x');
    expect(text('opencode').mcp.servers.gosite.type).toBe('remote');
  });
});

describe('mixesLogsAndChanges', () => {
  it('flags only the combination', () => {
    expect(mixesLogsAndChanges(['logs:read', 'websites:read'])).toBe(false);
    expect(mixesLogsAndChanges(['websites:read', 'websites:write'])).toBe(false);
    expect(mixesLogsAndChanges(['logs:read', 'websites:write'])).toBe(true);
    expect(mixesLogsAndChanges(['docker:read', 'nginx:manage'])).toBe(true);
  });
});
