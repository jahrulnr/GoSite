# Command line

Run it inside the container: `docker exec gosite gosite COMMAND`, or `ssh HOST docker exec gosite gosite COMMAND`. The container may have another name; see `docker ps`.

- `--json` prints one document: `{"ok": true, "data": ...}` or `{"ok": false, "error": {"code", "message", "hint"}}`.
- `--dry-run` on every change shows the diff and changes nothing.
- `gosite help COMMAND` lists the flags. `gosite help --json` lists everything.
- Exit codes: 0 ok, 1 failed or a problem was found, 2 wrong usage, 3 not found, 4 value rejected, 5 conflict, 6 nginx refused the config, 7 not root or not in the container.

## When to use which

The command line is enough when you have a shell on the server. It also does things that MCP does not: add, change, and run cron jobs, edit the global nginx config, delete site files, import a certificate.

MCP fits when there is no shell, when access should be limited to some actions or to reading, when changes should be tied to a named token in the audit log, and for log searches and traffic totals, which it counts on the server instead of printing lines.

Output of the command line is not filtered. `gosite site config get` and `gosite cron list` print secrets that MCP hides.
