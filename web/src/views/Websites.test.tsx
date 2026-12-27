import { describe, expect, it, vi, afterEach } from 'vitest';
import { fireEvent, render, cleanup, waitFor } from '@testing-library/preact';
import { AppProvider, useStore } from '../lib/store';
import type { ComponentChildren } from 'preact';
import { useEffect } from 'preact/hooks';
import type { UiMetaResponse } from '../api/types';
import { ApiError } from '../api/client';
import { SslModal, WebsiteModal, changedFields } from './Websites';

vi.mock('../components/JobStream', () => ({ JobStreamModal: () => null }));
vi.mock('../components/Layout', () => ({
  Page: ({ children }: { children: ComponentChildren }) => <div>{children}</div>,
  optionLabel: (o: { value: string; label: string }) => o.label,
}));

const META: UiMetaResponse = {
  app: { name: 'GoSite', env: 'production', logo_letter: 'G' },
  auth: {
    login_hint: '',
    remember_me: false,
    basic_auth_enabled: true,
    lockscreen_enabled: false,
    lock_after_seconds: 0,
  },
  navigation: [],
  files: { roots: [], actions: [] },
  logs: { tail_kinds: [] },
  nginx: { test: { enabled: true }, reload: { enabled: true }, stub_status: { enabled: false }, vts: { enabled: false } },
  cron: { run_every_options: [], manual_run: { enabled: true } },
  mounts: { default_options: '', dump_default: '', fsck_default: '', fs_types: [], example: '' },
  traffic: { ranges: [] },
  docker: { restart: { enabled: true }, stop: { enabled: true }, logs: { enabled: true } },
  websites: {
    types: [
      { value: 'static', label: 'Static site', hint: 'Serve files from a folder.' },
      { value: 'proxy', label: 'Reverse proxy', hint: 'Forward traffic to an upstream service.' },
    ],
    web_root: '/www',
    static_path_hint: '/www/example-site',
    proxy_upstream_hint: 'http://127.0.0.1:3000',
  },
};

function SetMeta({ meta }: Readonly<{ meta: UiMetaResponse | undefined }>): ComponentChildren {
  const { setMeta } = useStore();
  useEffect(() => {
    setMeta(meta);
  }, [meta, setMeta]);
  return null;
}

const SAMPLE_SITE = {
  id: 0,
  name: 'BangunInfo',
  domain: 'banguninfo.com',
  path: '',
  type: 'proxy' as const,
  upstream: 'http://127.0.0.1:3000',
  active: false,
  ssl: false,
  config: '',
  created_at: '',
  updated_at: '',
};

describe('WebsiteModal select', () => {
  afterEach(() => {
    cleanup();
  });

  it('renders type select with both options as visible <option> elements', () => {
    const { container } = render(
      <AppProvider>
        <SetMeta meta={META} />
        <WebsiteModal site={SAMPLE_SITE} onClose={vi.fn()} onSaved={vi.fn()} />
      </AppProvider>,
    );
    // jsdom may not open <dialog> as a top-layer; query inside the rendered tree.
    const select = container.querySelector('select.select') as HTMLSelectElement | null;
    expect(select).toBeTruthy();
    const options = Array.from(select!.options);
    expect(options).toHaveLength(2);
    // Regression: option text must equal the label, not the value, and must NOT
    // be empty (some browsers paint a focus halo over the option text if the
    // value attribute is missing or label is empty).
    expect(options[0]?.text).toBe('Static site');
    expect(options[0]?.value).toBe('static');
    expect(options[1]?.text).toBe('Reverse proxy');
    expect(options[1]?.value).toBe('proxy');
    // Reverse proxy is selected by default in this fixture.
    expect(select!.value).toBe('proxy');
  });

  it('preserves Upstream field (not Path) when type is proxy', () => {
    const { container } = render(
      <AppProvider>
        <SetMeta meta={META} />
        <WebsiteModal site={SAMPLE_SITE} onClose={vi.fn()} onSaved={vi.fn()} />
      </AppProvider>,
    );
    const labels = Array.from(container.querySelectorAll('.field > span:first-child')).map(
      (el) => el.textContent,
    );
    // The 3rd field label is dynamic: "Upstream" for proxy, "Path" for static.
    expect(labels).toContain('Upstream');
    expect(labels).not.toContain('Path');
  });

  it('validates and saves proxy sites with type, upstream, and active state', async () => {
    const validate = vi.fn(async () => ({ valid: true }));
    const create = vi.fn(async () => ({ ...SAMPLE_SITE, id: 1 }));
    const endpoints = await import('../api/endpoints');
    const api = (endpoints as unknown as { websites: { validate: typeof validate; create: typeof create } }).websites;
    api.validate = validate;
    api.create = create;

    const { container } = render(
      <AppProvider>
        <SetMeta meta={META} />
        <WebsiteModal site={{ ...SAMPLE_SITE, name: 'bangunsoft', domain: 'bangunsoft.com', upstream: 'http://banguninfo_vsh:8234', active: true }} onClose={vi.fn()} onSaved={vi.fn()} />
      </AppProvider>,
    );

    const validateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find((button) => button.textContent?.includes('Validate'));
    expect(validateButton).toBeTruthy();
    fireEvent.click(validateButton as HTMLButtonElement);
    await waitFor(() => expect(validate).toHaveBeenCalled());
    expect(validate).toHaveBeenCalledWith(expect.objectContaining({
      domain: 'bangunsoft.com',
      type: 'proxy',
      upstream: 'http://banguninfo_vsh:8234',
      active: true,
    }));

    fireEvent.submit(container.querySelector('#website-form') as HTMLFormElement);
    await waitFor(() => expect(create).toHaveBeenCalled());
    expect(create).toHaveBeenCalledWith(expect.objectContaining({
      domain: 'bangunsoft.com',
      type: 'proxy',
      upstream: 'http://banguninfo_vsh:8234',
      active: true,
    }));
  });
});

const EXISTING = { ...SAMPLE_SITE, id: 7, conf: 'banguninfo.com' };

describe('editing an existing website', () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  const form = { name: 'BangunInfo', domain: 'banguninfo.com', path: '', type: 'proxy', upstream: 'http://127.0.0.1:3000', active: false };

  it('sends only what changed, so the rest of the config is left alone', () => {
    expect(changedFields(EXISTING, form)).toEqual({});
    expect(changedFields(EXISTING, { ...form, upstream: 'http://app:80' })).toEqual({ upstream: 'http://app:80' });
    expect(changedFields(EXISTING, { ...form, type: 'static', path: '/www/x' })).toEqual({ type: 'static', path: '/www/x' });
    expect(changedFields({ ...EXISTING, type: 'custom' }, { ...form, type: 'custom', name: 'New' })).toEqual({ name: 'New' });
  });

  async function saveAsStatic(confirmed: boolean) {
    const update = vi.fn()
      .mockRejectedValueOnce(new ApiError(409, 'CONFIG_CUSTOMIZED', 'edited by hand'))
      .mockResolvedValueOnce({ ...EXISTING, warnings: [] });
    const endpoints = await import('../api/endpoints');
    (endpoints as unknown as { websites: { update: typeof update } }).websites.update = update;
    vi.stubGlobal('confirm', vi.fn(() => confirmed));
    const onSaved = vi.fn();
    const { container } = render(
      <AppProvider>
        <SetMeta meta={META} />
        <WebsiteModal site={EXISTING} onClose={vi.fn()} onSaved={onSaved} />
      </AppProvider>,
    );
    fireEvent.change(container.querySelector('select.select') as HTMLSelectElement, { target: { value: 'static' } });
    fireEvent.submit(container.querySelector('#website-form') as HTMLFormElement);
    await waitFor(() => expect(globalThis.confirm).toHaveBeenCalled());
    return { update, onSaved };
  }

  it('asks before a type change replaces a hand-edited config', async () => {
    const { update, onSaved } = await saveAsStatic(true);
    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    expect(update.mock.calls[0]?.[1]).not.toHaveProperty('force');
    expect(update.mock.calls[1]?.[1]).toMatchObject({ type: 'static', force: true });
  });

  it('changes nothing when that question is declined', async () => {
    const { update, onSaved } = await saveAsStatic(false);
    expect(update).toHaveBeenCalledTimes(1);
    expect(onSaved).not.toHaveBeenCalled();
  });

  it('points to the config editor for a hand-written site', () => {
    const { container } = render(
      <AppProvider>
        <SetMeta meta={META} />
        <WebsiteModal site={{ ...EXISTING, type: 'custom' }} onClose={vi.fn()} onSaved={vi.fn()} />
      </AppProvider>,
    );
    expect((container.querySelector('select.select') as HTMLSelectElement).value).toBe('custom');
    expect(container.textContent).toContain('written by hand');
    expect(container.textContent).not.toContain('Upstream');
  });
});

describe('SslModal', () => {
  afterEach(cleanup);

  it('shows the certificate and leaves the key field empty', async () => {
    const endpoints = await import('../api/endpoints');
    (endpoints as unknown as { ssl: { status: unknown } }).ssl.status = vi.fn(async () => ({
      enabled: true, expired: false, self_signed: true, public_pem: 'CERT',
    }));
    const { container } = render(<AppProvider><SslModal site={EXISTING} onClose={vi.fn()} /></AppProvider>);
    await waitFor(() => expect(container.querySelectorAll('textarea')).toHaveLength(2));
    const [cert, key] = Array.from(container.querySelectorAll('textarea'));
    expect(cert?.value).toBe('CERT');
    expect(key?.value).toBe('');
    expect(container.textContent).toContain('self-signed placeholder');
  });
});
