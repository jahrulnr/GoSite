import { useEffect, useState } from 'preact/hooks';
import { ssl, websites } from '../api/endpoints';
import type { Website, WebsiteCreateRequest, WebsiteUpdateRequest } from '../api/types';
import {
  IconEdit,
  IconPause,
  IconPlay,
  IconPlus,
  IconSettings,
  IconShield,
  IconTrash,
} from '../components/Icons';
import { JobStreamModal } from '../components/JobStream';
import { CodeEditor } from '../components/CodeEditor';
import { AsyncView, Badge, EmptyState, ErrorState, Field, InlineNotice, Modal, Spinner } from '../components/Ui';
import { Page, optionLabel } from '../components/Layout';
import { formatDate, displayPath } from '../lib/format';
import { humanizeError, humanizeValidation } from '../lib/errors';
import { useAction, useAsync } from '../lib/hooks';
import { validateSiteNginx } from '../lib/nginxValidate';
import { useStore } from '../lib/store';

/** The fields that differ from the site as it was loaded. */
export function changedFields(site: Website, form: WebsiteCreateRequest): WebsiteUpdateRequest {
  const out: WebsiteUpdateRequest = {};
  if (form.name !== site.name) out.name = form.name;
  if (form.domain !== site.domain) out.domain = form.domain;
  if (form.type !== site.type) out.type = form.type;
  if (form.type === 'static' && (out.type || form.path !== site.path)) out.path = form.path;
  if (form.type === 'proxy' && (out.type || form.upstream !== site.upstream)) out.upstream = form.upstream;
  if (Boolean(form.active) !== site.active) out.active = Boolean(form.active);
  return out;
}

export function WebsiteModal({ site, onClose, onSaved }: Readonly<{ site: Website; onClose: () => void; onSaved: () => void }>) {
  const { meta, toast } = useStore();
  const pathHint = meta?.websites?.static_path_hint ?? '';
  const initialPath = site.path || (site.id ? '' : (site.type === 'proxy' ? '' : pathHint));
  const [form, setForm] = useState<WebsiteCreateRequest>({
    name: site.name,
    domain: site.domain,
    path: initialPath,
    type: site.type,
    upstream: site.upstream,
    active: site.active,
  });
  const [validation, setValidation] = useState<{ text: string; ok: boolean }>();
  const save = useAction((force: boolean) => {
    if (!site.id) return websites.create(payload());
    const body = changedFields(site, form);
    return websites.update(site.id, force ? { ...body, force } : body);
  });
  const validate = useAction(websites.validate);

  const setField = (key: keyof WebsiteCreateRequest, value: string | boolean) => setForm((current) => ({ ...current, [key]: value }));
  const onTypeChange = (type: string) => {
    setForm((current) => {
      if (type === 'proxy') return { ...current, type, path: '' };
      // Static sites need a path; default to the hint if the user hasn't entered one.
      return { ...current, type, path: current.path || pathHint };
    });
  };
  const payload = (): WebsiteCreateRequest => ({ ...form, path: form.type === 'proxy' ? '' : form.path });
  const onValidate = async () => {
    try {
      const res = await validate.run({ ...payload(), id: site.id || undefined });
      const result = humanizeValidation(res?.valid ? 'Valid' : res?.reason ?? res?.message ?? 'Not valid', meta);
      setValidation(result);
      toast(result.ok ? 'Validation passed' : result.text, result.ok ? 'info' : 'error');
    } catch (err) {
      toast(humanizeError(err as Error, meta), 'error');
    }
  };
  const onSubmit = async (event: Event) => {
    event.preventDefault();
    const attempt = async (force: boolean) => {
      const saved = await save.run(force);
      toast(`${form.domain} saved`);
      saved?.warnings?.forEach((text) => toast(text, 'info'));
      onSaved();
    };
    try {
      await attempt(false);
    } catch (err) {
      const replace = (err as { code?: string }).code === 'CONFIG_CUSTOMIZED'
        && globalThis.confirm(`The config of ${site.domain} was edited by hand. Changing the type writes a new one from the template. The current version is kept as a backup. Continue?`);
      try {
        if (!replace) throw err;
        await attempt(true);
      } catch (final) {
        toast(humanizeError(final as Error, meta), 'error');
      }
    }
  };
  // gosite edits single values only in configs it understands.
  const custom = site.type === 'custom' && form.type === 'custom';
  const types = meta?.websites?.types ?? [{ value: form.type, label: form.type }];
  const pathFieldHint = form.type === 'proxy'
    ? meta?.websites?.proxy_upstream_hint
    : pathHint || `Folder inside ${meta?.websites?.web_root ?? 'web root'}`;

  return (
    <Modal
      title={site.id ? `Edit ${site.domain}` : 'New website'}
      onClose={onClose}
      footer={
        <>
          <span class="dim" style="font-size:12px;margin-right:auto;font-family:var(--mono);">Validate checks the path before you save.</span>
          <button type="button" class="btn" onClick={onValidate}>{validate.loading ? <Spinner /> : <><IconShield /> Validate</>}</button>
          <button type="submit" form="website-form" class="btn primary" disabled={save.loading}>{save.loading ? <Spinner /> : 'Save'}</button>
        </>
      }
    >
      <form id="website-form" onSubmit={onSubmit}>
        <div class="grid cols-2">
          <Field label="Name"><input class="input" value={form.name} onInput={(e) => setField('name', (e.target as HTMLInputElement).value)} required /></Field>
          <Field label="Domain"><input class="input" value={form.domain} onInput={(e) => setField('domain', (e.target as HTMLInputElement).value)} required /></Field>
        </div>
        <Field label="Type" hint={meta?.websites?.types?.find((t) => t.value === form.type)?.hint}>
          <select class="select" value={form.type} onChange={(e) => onTypeChange((e.target as HTMLSelectElement).value)}>
            {site.type === 'custom' && <option value="custom">Custom config</option>}
            {types.map((item) => <option key={item.value} value={item.value}>{item.label}</option>)}
          </select>
        </Field>
        {custom && <InlineNotice kind="info">This config was written by hand. Edit its folder or upstream under Nginx config.</InlineNotice>}
        {!custom && <Field
          label={form.type === 'proxy' ? 'Upstream' : 'Path'}
          hint={pathFieldHint}
          error={validation && !validation.ok ? validation.text : undefined}
        >
          <input
            class="input mono"
            value={form.type === 'proxy' ? form.upstream ?? '' : form.path}
            placeholder={form.type === 'proxy' ? meta?.websites?.proxy_upstream_hint : pathHint}
            onInput={(e) => setField(form.type === 'proxy' ? 'upstream' : 'path', (e.target as HTMLInputElement).value)}
            required
          />
        </Field>}
        <label class="row wrap" style="font-size:13px;color:var(--text-muted);">
          <input type="checkbox" checked={Boolean(form.active)} onChange={(e) => setField('active', (e.target as HTMLInputElement).checked)} />
          <span>Active after save</span>
        </label>
        {validation && (
          <InlineNotice kind={validation.ok ? 'ok' : 'danger'}>{validation.text}</InlineNotice>
        )}
        {save.error && <ErrorState error={save.error} message={humanizeError(save.error, meta)} />}
      </form>
    </Modal>
  );
}

export function SslModal({ site, onClose }: Readonly<{ site: Website; onClose: () => void }>) {
  const { toast } = useStore();
  const status = useAsync(() => ssl.status(site.id), [site.id]);
  const [pub, setPub] = useState('');
  const [priv, setPriv] = useState('');
  const [streamUrl, setStreamUrl] = useState<string>();
  const manual = useAction(() => ssl.uploadManual(site.id, pub || String(status.data?.public_pem ?? ''), priv));
  const certbot = useAction(() => ssl.startCertbot(site.id));

  const saveManual = async (event: Event) => {
    event.preventDefault();
    try {
      await manual.run();
      toast(`${site.domain} SSL updated`);
      setPriv('');
      status.reload();
    } catch (err) {
      toast(humanizeError(err as Error), 'error');
    }
  };

  const runCertbot = async () => {
    try {
      const res = await certbot.run();
      if (res?.job_id) {
        setStreamUrl(ssl.certbotStreamUrl(site.id, res.job_id));
      }
      toast(res?.message ?? 'Certbot queued');
      status.reload();
    } catch (err) {
      toast(humanizeError(err as Error), 'error');
    }
  };

  return (
    <>
      <Modal title={`SSL · ${site.domain}`} onClose={onClose} wide footer={<button type="button" class="btn primary" onClick={runCertbot} disabled={certbot.loading}>{certbot.loading ? <Spinner /> : <IconPlay />} Certbot</button>}>
        <AsyncView state={status}>
          {(data) => (
            <div class="col">
              <div class="grid cols-3">
                <div class="stat info"><div class="label">Enabled</div><div class="value" style="font-size:20px;">{data.enabled ? 'Yes' : 'No'}</div></div>
                <div class={`stat ${data.expired ? 'danger' : 'info'}`}><div class="label">Expired</div><div class="value" style="font-size:20px;">{data.expired ? 'Yes' : 'No'}</div></div>
                <div class="stat info"><div class="label">Expires</div><div class="value" style="font-size:20px;">{formatDate(data.expires_at)}</div></div>
              </div>
              <form onSubmit={saveManual}>
                {data.self_signed && <InlineNotice kind="info">This is the self-signed placeholder, so browsers show a warning. Run Certbot or paste a certificate.</InlineNotice>}
                {!data.self_signed && data.issuer && <div class="dim" style="font-size:12px;">Issued by {data.issuer}{data.dns_names?.length ? ` for ${data.dns_names.join(', ')}` : ''}</div>}
                <Field label="Certificate chain"><textarea class="textarea" value={pub || String(data.public_pem ?? '')} onInput={(e) => setPub((e.target as HTMLTextAreaElement).value)} /></Field>
                <Field label="Private key" hint="The saved key is never shown. Paste the key that belongs to the certificate above."><textarea class="textarea" value={priv} required onInput={(e) => setPriv((e.target as HTMLTextAreaElement).value)} /></Field>
                {manual.error && <ErrorState error={manual.error} />}
                {certbot.error && <ErrorState error={certbot.error} />}
                <button type="submit" class="btn" disabled={manual.loading}>{manual.loading ? <Spinner /> : <IconEdit />} Save manual SSL</button>
              </form>
            </div>
          )}
        </AsyncView>
      </Modal>
      {streamUrl && <JobStreamModal title={`Certbot ${site.domain}`} streamUrl={streamUrl} onClose={() => setStreamUrl(undefined)} />}
    </>
  );
}

function WebsiteConfigModal({ site, onClose }: Readonly<{ site: Website; onClose: () => void }>) {
  const { toast } = useStore();
  const state = useAsync(() => websites.nginxConfig(site.id), [site.id]);
  const [config, setConfig] = useState('');
  const [hash, setHash] = useState<string>();
  const [notice, setNotice] = useState<{ kind: 'ok' | 'danger'; text: string }>();
  const test = useAction(() => websites.testNginxConfig(site.id, config));
  const save = useAction(() => websites.updateNginxConfig(site.id, config, hash));

  useEffect(() => {
    if (state.data === undefined) return;
    setConfig(state.data.config);
    setHash(state.data.hash);
  }, [state.data]);

  const onTest = async () => {
    setNotice(undefined);
    try {
      await test.run();
      setNotice({ kind: 'ok', text: 'Configuration syntax OK' });
      toast('Configuration syntax OK');
    } catch (err) {
      const msg = humanizeError(err as Error);
      setNotice({ kind: 'danger', text: msg });
      toast(msg, 'error');
    }
  };

  const submit = async (event: Event) => {
    event.preventDefault();
    setNotice(undefined);
    try {
      const saved = await save.run();
      if (saved) setHash(saved.hash);
      setNotice({ kind: 'ok', text: `${site.domain} config saved` });
      toast(`${site.domain} config saved`);
    } catch (err) {
      const msg = humanizeError(err as Error);
      setNotice({ kind: 'danger', text: msg });
      toast(msg, 'error');
    }
  };

  return (
    <Modal
      title={`Nginx config · ${site.domain}`}
      onClose={onClose}
      wide
      footer={
        <>
          {notice && <InlineNotice kind={notice.kind}>{notice.text}</InlineNotice>}
          <button type="button" class="btn" onClick={onTest} disabled={test.loading}>
            {test.loading ? <Spinner /> : <><IconShield /> Test</>}
          </button>
          <button type="submit" form="website-config" class="btn primary" disabled={save.loading}>
            {save.loading ? <Spinner /> : 'Save config'}
          </button>
        </>
      }
    >
      <AsyncView state={state}>
        {() => (
          <form id="website-config" onSubmit={submit}>
            <CodeEditor
              value={config}
              onChange={setConfig}
              language="nginx"
              minHeight="360px"
              placeholder="# nginx site configuration"
              onValidate={(text, signal) => validateSiteNginx(site.id, text, signal)}
            />
            {save.error && <ErrorState error={save.error} />}
          </form>
        )}
      </AsyncView>
    </Modal>
  );
}

export function WebsitesView() {
  const { meta, toast } = useStore();
  const state = useAsync(() => websites.list());
  const [editing, setEditing] = useState<Website | null>(null);
  const [sslSite, setSslSite] = useState<Website | null>(null);
  const [configSite, setConfigSite] = useState<Website | null>(null);
  // Sites can change outside this page, from the CLI or an editor.
  const { reload } = state;
  useEffect(() => {
    globalThis.addEventListener('focus', reload);
    return () => globalThis.removeEventListener('focus', reload);
  }, [reload]);
  const toggle = useAction(websites.toggle);
  const remove = useAction(websites.remove);

  const onToggle = async (site: Website) => {
    try {
      const res = await toggle.run(site.id);
      toast(`${site.domain} updated`);
      res?.warnings?.forEach((text) => toast(text, 'info'));
      state.reload();
    } catch (err) {
      toast(humanizeError(err as Error, meta), 'error');
    }
  };

  const onRemove = async (site: Website) => {
    if (!globalThis.confirm(`Delete the config of ${site.domain}? A backup is kept and the website files stay.`)) return;
    try {
      await remove.run(site.id, false);
      toast(`${site.domain} deleted`);
      state.reload();
    } catch (err) {
      toast(humanizeError(err as Error, meta), 'error');
    }
  };

  return (
    <Page
      title="Websites"
      subtitle={`Sites are stored under ${meta?.websites?.web_root ?? 'the web folder'}`}
      eyebrow="operate"
      actions={<button type="button" class="btn primary" onClick={() => setEditing({ id: 0, name: '', domain: '', path: '', type: meta?.websites?.types?.[0]?.value ?? 'static', ssl: false, active: false })}><IconPlus /> New</button>}
    >
      <AsyncView state={state} isEmpty={(rows) => rows.length === 0} empty={<EmptyState title="No websites yet" hint="Add your first site to get started." />}>
        {(rows) => (
          <div class="card">
            <div class="table-wrap">
              <table class="table">
                <thead>
                  <tr><th>Domain</th><th>Type</th><th>Path / upstream</th><th>Status</th><th>SSL</th><th class="right">Actions</th></tr>
                </thead>
                <tbody>
                  {rows.map((site) => (
                    <tr key={site.id}>
                      <td>
                        <strong>{site.name}</strong>
                        <div class="mono dim" style="font-size:11px;">{[site.domain, ...(site.aliases ?? [])].join(' ')}</div>
                        {site.conf && site.conf !== site.domain && <div class="mono dim" style="font-size:11px;">{site.conf}.conf</div>}
                        {site.problem && <div style="font-size:12px;color:var(--danger);max-width:360px;white-space:normal;">{site.problem}</div>}
                      </td>
                      <td><span class="badge info" style="font-size:10px;padding:2px 7px;">{site.type === 'custom' ? 'Custom' : optionLabel(meta?.websites?.types, site.type)}</span></td>
                      <td class="mono truncate" title={site.type === 'proxy' ? site.upstream : site.path} style="max-width:240px;">
                        {site.type === 'proxy' ? site.upstream : displayPath(meta?.websites?.web_root, site.path)}
                      </td>
                      <td><Badge kind={site.active ? 'ok' : 'off'}>{site.active ? 'active' : 'disabled'}</Badge></td>
                      <td><Badge kind={site.ssl ? 'ok' : 'off'}>{site.ssl ? 'enabled' : 'off'}</Badge></td>
                      <td class="right nowrap">
                        <button
                          type="button"
                          class="btn sm ghost"
                          onClick={() => onToggle(site)}
                          data-tip={site.active ? 'Disable site' : 'Enable site'}
                          aria-label={site.active ? 'Disable site' : 'Enable site'}
                        >
                          {site.active ? <IconPause /> : <IconPlay />}
                        </button>
                        <button type="button" class="btn sm ghost" onClick={() => setSslSite(site)} data-tip="SSL certificates" aria-label="SSL certificates"><IconShield /></button>
                        <button type="button" class="btn sm ghost" onClick={() => setConfigSite(site)} data-tip="Nginx config" aria-label="Nginx config"><IconSettings /></button>
                        <button type="button" class="btn sm ghost" onClick={() => setEditing(site)} data-tip="Edit website" aria-label="Edit website"><IconEdit /></button>
                        <button type="button" class="btn sm danger" onClick={() => onRemove(site)} data-tip="Delete website" aria-label="Delete website"><IconTrash /></button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )}
      </AsyncView>
      {editing && <WebsiteModal site={editing} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); state.reload(); }} />}
      {sslSite && <SslModal site={sslSite} onClose={() => setSslSite(null)} />}
      {configSite && <WebsiteConfigModal site={configSite} onClose={() => setConfigSite(null)} />}
    </Page>
  );
}
