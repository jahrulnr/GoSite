# Upgrade: nginx files replace the websites table

**Status:** Implemented

Older versions kept a copy of every website in SQLite and wrote nginx files from it. The two drifted apart whenever someone edited a file. Now the files in `site.d` and `active.d` are the only source. SQLite keeps an id and a label per file in `site_meta`.

## What the upgrade does

Migration `011_site_meta.sql` runs on the first start. It copies the id and name of each row in `websites` and nothing else. It changes no nginx file, certificate, or document root, and it leaves the `websites` table as it was. Ids stay the same, so API clients and plugins keep working.

After the start:

- Sites whose config was written by hand now show up in the panel.
- Values come from the file. If the panel used to show something else, the file is what nginx was serving all along.
- A site that exists only in the old table has no file, so nginx never served it. It leaves the list, and `gosite doctor` names it.

## Steps

1. Back up the storage volume, as with any upgrade.
2. Start the new image.
3. Run `docker exec gosite gosite doctor` and read what it reports.

`doctor` may say that HTTP/3 is off for older static sites. Their template asked for a socket option that nginx allows once, and the automatic repair commented the line out. Change it to `listen 443 quic;` to turn HTTP/3 on.

## Changes for API clients

| Endpoint | Change |
|----------|--------|
| `GET /websites` | Adds `aliases`, `conf`, and `problem`. `type` can be `custom`. `path` is empty for a proxy. `config` is gone |
| `PUT /websites/{id}` | Fields left out keep their value. A type change on a hand-edited config returns 409 `CONFIG_CUSTOMIZED` unless `force` is true |
| `GET /websites/{id}/nginx-config` | Adds `hash` |
| `PUT /websites/{id}/nginx-config` | Send `hash` back to get 409 `CONFIG_CHANGED` instead of overwriting a newer version |
| `GET /websites/{id}/ssl` | No longer has `private_pem`. Adds `issuer`, `dns_names`, and `self_signed` |

## Going back

The old table still holds what it had on the day of the upgrade. To include everything changed since, refresh it right before starting the old image:

```bash
docker exec gosite gosite site export-legacy
```

Then start the older version. It ignores the `site_meta` table. Two things to know:

- Older versions find a config by domain, so a file that is not named after its domain shows under its file name.
- Saving a site in the older panel writes its config from the template again.

Upgrading a second time picks up the files as they are then.
