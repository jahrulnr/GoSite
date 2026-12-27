-- 011_site_meta.sql: nginx config files become the only source for websites.
--
-- site_meta keeps the two things nginx cannot say: a stable numeric id for the
-- API and an optional display label. Domain, path, type, upstream, SSL, and
-- enabled state are read from site.d and active.d on every request.
--
-- The old websites table is left exactly as it is. GoSite no longer reads or
-- writes it, so an older version can still start from it. Run
-- `gosite site export-legacy` before a downgrade to refresh it from nginx.

CREATE TABLE IF NOT EXISTS site_meta (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conf TEXT NOT NULL UNIQUE,
    label TEXT NOT NULL DEFAULT '',
    -- 0 until a config file for this row has been found on disk.
    seen INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

INSERT INTO site_meta (id, conf, label)
SELECT MIN(id), domain, CASE WHEN name = domain THEN '' ELSE name END
FROM websites
WHERE TRIM(domain) <> ''
GROUP BY domain;
