# Changes

Every change is previewed first: call, read the diff, call again with `confirm`.

## Add a reverse proxy

1. `list_containers` to get the container's name, if the user did not give an address.
2. `create_site` with `domain`, `type: proxy`, `upstream: http://name:port`. Use the port inside the container, not the published one. The container must share a Docker network with gosite.
3. The preview warns when nothing answers at the upstream. Settle that before confirming.
4. `diagnose_site` to see it work, then `issue_certificate` once DNS points here.

WebSocket headers are part of the template.

## Add a static site

`create_site` with `domain`, `type: static`, and `root` as a folder name inside the web root. The folder is created when it is missing.

## Edit nginx directives

1. `get_site` with `include: [config]`.
2. `edit_site_config` with `edits`, a list of `find` and `replace`. `find` must occur exactly once, so take a whole line and its neighbour when in doubt. To insert, repeat the found line in `replace` and add yours.
3. nginx tests the result. On an error nothing was changed; fix your edit and call again.

Examples: a larger upload limit is `client_max_body_size 50m;` in the `server` block. A block for one address is `deny 203.0.113.9;`. A redirect is `return 301 https://new.example$request_uri;`.

Use `update_site` for the upstream, folder, domain, or on and off. It also handles configs where the value stands in more than one place.

## Undo

- `restore_site_config` with only `site` goes back to the version before the current one. Calling it twice returns to where you started.
- For an older version, `get_site` with `include: [history]` lists `saved_versions`; pass one as `version`.
- `changes` in the history covers the command line and MCP. An edit in the panel shows only as a new saved version.
- A deleted site comes back with `restore_site_config`, the old domain, and `enable: true`.

## Delete

`delete_site` removes the config and keeps the files. Deleting files is left to the user: `gosite site delete SITE --files --yes`. To take a site offline for a while, use `update_site` with `enabled: false`.
