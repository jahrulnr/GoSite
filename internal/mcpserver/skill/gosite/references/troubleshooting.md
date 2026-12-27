# Troubleshooting

Start with `diagnose_site`. `cause` is the most likely reason, `checks` lists what was tested, `config_changed_at` tells whether it began with a change.

## 502 Bad Gateway

nginx could not talk to the app.

- "nothing listens on port X; it does answer on port Y": the app uses another port. Fix the target: `update_site` with `upstream: http://name:Y`. Leave the container alone.
- "does not resolve": the container is stopped, renamed, or on another Docker network. Check `list_containers`. A stopped container starts with `restart_container`. Another network is for the user to fix in Docker.
- "gets no valid HTTP answer": the port speaks another protocol, often HTTPS. Use `https://` in the upstream.
- The container is up but nothing answers: read `container_logs`. The app is probably still starting or crashed inside.

## 504 Gateway Timeout

The app accepts connections and is too slow. Find the slow pages with `search_logs` (`status: 504`, `group_by: path`) and read `container_logs`. A longer `proxy_read_timeout` hides the problem, so offer it only for pages that are slow on purpose.

## 500 or 503 from the app

The proxy works, the app fails. nginx has nothing to fix. Read `container_logs` with `contains: error`.

## 403 Forbidden

- Static site: no index file in the folder, or nginx may not read it.
- Any site: a `deny` or `auth_basic` line. Look at `get_site` with `include: [config, history]`. If a recent change added it, `restore_site_config` takes it back.

## 404 Not Found

- Every page: wrong folder, or the domain is not in `server_name`, so another site answered.
- One page: the file or route does not exist. Single page apps need `try_files $uri /index.html;`.

## Slow, or too many requests

`search_logs` with `group_by: client`, then `group_by: agent`. One client with most of the requests is a crawler or an attack. A block is a `deny ADDRESS;` line inside the `server` block, added with `edit_site_config`. Show the user the address first.

## Nothing answers, or the wrong site answers

`server_overview` shows whether nginx runs and its config is valid. A disabled site is served by the default site. Two files with the same domain show up as `duplicate-domain`.
