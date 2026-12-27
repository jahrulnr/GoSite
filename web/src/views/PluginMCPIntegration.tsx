import { useMemo, useState } from 'preact/hooks';
import { plugins } from '../api/endpoints';
import type { IntegrationToken, PluginVersion } from '../api/types';
import { IconCopy, IconShield, IconTrash } from '../components/Icons';
import { Page } from '../components/Layout';
import { AsyncView, Badge, EmptyState, Field, InlineNotice, Modal, Spinner } from '../components/Ui';
import { formatDate, formatRelative } from '../lib/format';
import { humanizeError } from '../lib/errors';
import { useAction, useAsync } from '../lib/hooks';
import { httpClients, mixesLogsAndChanges, SKILL_COMMAND, SSH_COMMAND } from '../lib/mcpClients';
import { useStore } from '../lib/store';

const READ_SCOPES = [
  'system:read', 'websites:read', 'logs:read', 'metrics:read', 'docker:read', 'cron:read', 'nginx:read', 'plugins:read',
];
const WRITE_SCOPES = ['websites:write', 'ssl:write'];
const MANAGE_SCOPES = ['nginx:manage', 'docker:manage'];

function manifestCeiling(plugin: PluginVersion): string[] {
  const perms = plugin.manifest?.permissions ?? [];
  return perms.length ? perms : READ_SCOPES;
}

function groupScopes(manifestScopes: string[]) {
  const inManifest = (scope: string) => manifestScopes.includes(scope);
  return {
    read: READ_SCOPES.filter(inManifest),
    write: WRITE_SCOPES.filter(inManifest),
    manage: MANAGE_SCOPES.filter(inManifest),
  };
}

function defaultScopes(manifestScopes: string[]) {
  const groups = groupScopes(manifestScopes);
  return groups.read.length ? groups.read : manifestScopes.slice(0, 1);
}

async function copyText(text: string, toast: (message: string, kind?: 'error') => void) {
  try {
    await navigator.clipboard.writeText(text);
    toast('Copied');
  } catch {
    toast('Copy failed, select the text instead', 'error');
  }
}

function CopyBlock({ caption, text }: Readonly<{ caption: string; text: string }>) {
  const { toast } = useStore();
  return (
    <div>
      <div class="row wrap" style="justify-content:space-between;">
        <span class="dim">{caption}</span>
        <button type="button" class="btn sm ghost" onClick={() => copyText(text, toast)}><IconCopy /> Copy</button>
      </div>
      <pre class="logbox integration-mcp-json">{text}</pre>
    </div>
  );
}

function ConnectClients({ token }: Readonly<{ token: string }>) {
  const clients = httpClients(globalThis.location.origin, token);
  const [chosen, setChosen] = useState(clients[0].id);
  const client = clients.find((c) => c.id === chosen) ?? clients[0];
  return (
    <div class="col" style="gap:10px;">
      <div class="row wrap" role="group" aria-label="Agent">
        {clients.map((c) => (
          <button
            key={c.id}
            type="button"
            class={`btn sm ${c.id === client.id ? 'primary' : 'ghost'}`}
            aria-pressed={c.id === client.id}
            onClick={() => setChosen(c.id)}
          >
            {c.label}
          </button>
        ))}
      </div>
      <CopyBlock caption={client.where} text={client.text} />
      <p class="dim" style="margin:0;">
        The agent&apos;s computer must trust this panel&apos;s certificate. If your browser warned you about it, use the SSH way below.
      </p>
    </div>
  );
}

function ScopePicker({
  manifestScopes,
  value,
  onChange,
}: Readonly<{
  manifestScopes: string[];
  value: string[];
  onChange: (scopes: string[]) => void;
}>) {
  const groups = groupScopes(manifestScopes);
  const toggle = (scope: string) => {
    onChange(value.includes(scope) ? value.filter((s) => s !== scope) : [...value, scope]);
  };
  const renderGroup = (title: string, scopes: string[]) => scopes.length > 0 && (
    <div class="integration-scope-group">
      <div class="integration-scope-title">{title}</div>
      <div class="integration-scope-grid">
        {scopes.map((scope) => (
          <label key={scope} class="integration-scope-chip">
            <input
              type="checkbox"
              checked={value.includes(scope)}
              onChange={() => toggle(scope)}
            />
            <span class="mono">{scope}</span>
          </label>
        ))}
      </div>
    </div>
  );
  return (
    <div class="col" style="gap:10px;">
      {renderGroup('Read', groups.read)}
      {renderGroup('Write', groups.write)}
      {renderGroup('Manage', groups.manage)}
      {mixesLogsAndChanges(value) && (
        <InlineNotice kind="danger">
          Logs and container output contain text from strangers, which can try to steer an agent. Safer: one token for reading and a second one for changes.
        </InlineNotice>
      )}
    </div>
  );
}

function TokenRow({
  pluginID,
  row,
  manifestScopes,
  onChanged,
}: Readonly<{
  pluginID: string;
  row: IntegrationToken;
  manifestScopes: string[];
  onChanged: () => void;
}>) {
  const { toast } = useStore();
  const update = useAction(plugins.updateIntegrationToken);
  const revoke = useAction(plugins.revokeIntegrationToken);
  const [editing, setEditing] = useState(false);
  const [scopes, setScopes] = useState(row.scopes);
  const revoked = Boolean(row.revoked_at);

  const save = async () => {
    try {
      await update.run(pluginID, row.id, scopes);
      toast('Scopes updated');
      setEditing(false);
      onChanged();
    } catch (err) {
      toast(humanizeError(err as Error), 'error');
    }
  };

  const doRevoke = async () => {
    if (!globalThis.confirm(`Revoke token "${row.label || row.id}"?`)) return;
    try {
      await revoke.run(pluginID, row.id);
      toast('Token revoked');
      onChanged();
    } catch (err) {
      toast(humanizeError(err as Error), 'error');
    }
  };

  return (
    <div class={`integration-token-row${revoked ? ' revoked' : ''}`}>
      <div class="integration-token-head">
        <div>
          <strong>{row.label || 'untitled'}</strong>
          <div class="dim mono" style="font-size:12px;margin-top:2px;">{row.id}</div>
        </div>
        <div class="row wrap">
          {revoked ? <Badge kind="danger">revoked</Badge> : <Badge kind="ok">active</Badge>}
          {!revoked && (
            <>
              <button type="button" class="btn sm ghost" onClick={() => setEditing((v) => !v)}>
                {editing ? 'Cancel' : 'Edit scopes'}
              </button>
              <button type="button" class="btn sm danger ghost" disabled={revoke.loading} onClick={doRevoke}>
                {revoke.loading ? <Spinner /> : <><IconTrash /> Revoke</>}
              </button>
            </>
          )}
        </div>
      </div>
      <div class="integration-token-meta dim">
        <span>Created {formatRelative(row.created_at)}</span>
        {row.last_used_at && <span>Last used {formatRelative(row.last_used_at)}</span>}
        {row.expires_at && <span>Expires {formatDate(row.expires_at)}</span>}
      </div>
      {editing ? (
        <div class="integration-token-edit">
          <ScopePicker manifestScopes={manifestScopes} value={scopes} onChange={setScopes} />
          <button type="button" class="btn sm primary" disabled={update.loading || scopes.length === 0} onClick={save}>
            {update.loading ? <Spinner /> : 'Save scopes'}
          </button>
        </div>
      ) : (
        <div class="integration-token-scopes">
          {row.scopes.map((scope) => <Badge key={scope} kind="info">{scope}</Badge>)}
        </div>
      )}
    </div>
  );
}

export function PluginMCPIntegrationView({ plugin }: Readonly<{ plugin: PluginVersion }>) {
  const { meta, toast } = useStore();
  const manifestScopes = useMemo(() => manifestCeiling(plugin), [plugin]);
  const state = useAsync(() => plugins.listIntegrationTokens(plugin.plugin_id), [plugin.plugin_id]);
  const create = useAction(plugins.createIntegrationToken);

  const [createOpen, setCreateOpen] = useState(false);
  const [label, setLabel] = useState('cursor-laptop');
  const [scopes, setScopes] = useState(() => defaultScopes(manifestScopes));
  const [createdSecret, setCreatedSecret] = useState<string | null>(null);

  const submitCreate = async () => {
    try {
      const res = await create.run(plugin.plugin_id, { label: label.trim(), scopes });
      if (!res?.secret?.token) return;
      setCreatedSecret(res.secret.token);
      setCreateOpen(false);
      state.reload();
      toast('Integration token created');
    } catch (err) {
      toast(humanizeError(err as Error, meta), 'error');
    }
  };

  return (
    <Page
      title="MCP Integration"
      subtitle={`Scoped access tokens for ${plugin.name}`}
      eyebrow="integration"
      actions={(
        <button type="button" class="btn primary" onClick={() => { setScopes(defaultScopes(manifestScopes)); setCreateOpen(true); }}>
          Generate token
        </button>
      )}
    >
      <InlineNotice kind="info">
        An agent connects to <span class="mono">{globalThis.location.origin}/mcp</span> with a token, never your panel password. A token is shown <strong>once</strong>. Every change an agent makes needs a second, confirming call and lands in the audit log under the token&apos;s label.
      </InlineNotice>

      {createdSecret && (
        <section class="card integration-secret-card">
          <div class="card-head">
            <h3><IconShield /> New token — copy now</h3>
          </div>
          <div class="card-body">
            <Field label="Access token">
              <input class="input mono" readOnly value={createdSecret} onFocus={(e) => (e.currentTarget as HTMLInputElement).select()} />
            </Field>
            <ConnectClients token={createdSecret} />
          </div>
        </section>
      )}

      <AsyncView state={state} loadingLabel="Loading tokens">
        {(rows) => rows.length === 0 ? (
          <EmptyState title="No integration tokens" hint="Generate a token to connect Claude Code, Cursor, Codex, or another agent." />
        ) : (
          <div class="integration-token-list">
            {rows.map((row) => (
              <TokenRow
                key={row.id}
                pluginID={plugin.plugin_id}
                row={row}
                manifestScopes={manifestScopes}
                onChanged={state.reload}
              />
            ))}
          </div>
        )}
      </AsyncView>

      <section class="card" style="margin-top:16px;">
        <div class="card-head"><h3>Without a token</h3></div>
        <div class="card-body col" style="gap:14px;">
          <CopyBlock caption="The same tools over SSH, read-only. Use it as the command of a local (stdio) MCP server. Add --allow-changes to the end to allow changes." text={SSH_COMMAND} />
          <CopyBlock caption="Claude Code and VS Code load the gosite skill from this server by themselves. For Codex, Cursor, and others, install it once." text={SKILL_COMMAND} />
        </div>
      </section>

      {createOpen && (
        <Modal title="Generate integration token" onClose={() => setCreateOpen(false)}>
          <div class="col" style="gap:14px;">
            <Field label="Label">
              <input class="input" value={label} onInput={(e) => setLabel((e.target as HTMLInputElement).value)} placeholder="cursor-laptop" />
            </Field>
            <div>
              <div class="field-label">Scope whitelist</div>
              <ScopePicker manifestScopes={manifestScopes} value={scopes} onChange={setScopes} />
            </div>
            <div class="row wrap" style="justify-content:flex-end;">
              <button type="button" class="btn ghost" onClick={() => setCreateOpen(false)}>Cancel</button>
              <button type="button" class="btn primary" disabled={create.loading || !label.trim() || scopes.length === 0} onClick={submitCreate}>
                {create.loading ? <Spinner /> : 'Create token'}
              </button>
            </div>
          </div>
        </Modal>
      )}
    </Page>
  );
}
