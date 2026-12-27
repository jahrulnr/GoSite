package cli

// commands lists every command in the order help shows them.
func commands() []command {
	siteArg := "SITE"
	return []command{
		{name: "status", summary: "Show versions, nginx state, and site counts", run: runStatus},
		{name: "doctor", summary: "Check nginx, sites, certificates, and leftovers of older versions",
			detail: "Read-only. Exits 1 when it finds an error, 0 when there are only warnings.", run: runDoctor},

		{name: "site list", summary: "List websites as nginx has them", run: siteList},
		{name: "site show", args: siteArg, summary: "Show one website", run: siteShow, minArgs: 1, maxArgs: 1},
		{name: "site create", args: "DOMAIN (--root DIR | --proxy URL)", summary: "Create and enable a website", mutates: true,
			detail: "Writes site.d/DOMAIN.conf from the template, tests the whole nginx config, then reloads.\n" +
				"The site starts with a self-signed certificate; follow with `gosite ssl issue DOMAIN`.\n" +
				"Without --root or --proxy the folder is WEB_ROOT/DOMAIN.",
			run: siteCreate, minArgs: 1, maxArgs: 1, flags: func(c *call) {
				c.stringFlag("root", "document root inside the web root (static site)")
				c.stringFlag("proxy", "upstream such as http://app:3000 (reverse proxy)")
				c.stringFlag("name", "label shown in the panel")
				c.boolFlag("disabled", "create the config without enabling it")
			}},
		{name: "site update", args: siteArg, summary: "Change single values and keep the rest of the config", mutates: true,
			detail: "Only the values given are replaced, comments and custom directives stay.\n" +
				"Changing --type writes a fresh config from the template, so it needs --force when the config was edited by hand.",
			run: siteUpdate, minArgs: 1, maxArgs: 1, flags: func(c *call) {
				c.stringFlag("domain", "new main domain")
				c.stringFlag("root", "new document root")
				c.stringFlag("proxy", "new upstream")
				c.stringFlag("type", "static or proxy")
				c.stringFlag("name", "new label, empty to use the domain")
				c.boolFlag("force", "allow --type to replace a hand-edited config")
			}},
		{name: "site enable", args: siteArg, summary: "Enable a website and reload nginx", mutates: true, run: siteEnable, minArgs: 1, maxArgs: 1, flags: repairFlag},
		{name: "site disable", args: siteArg, summary: "Disable a website and keep its config", mutates: true, run: siteDisable, minArgs: 1, maxArgs: 1},
		{name: "site delete", args: siteArg, summary: "Delete a website's config, keeping a backup", mutates: true,
			detail: "Undo with `gosite site restore SITE --enable`. --files also deletes the document root, which cannot be undone, so it needs --yes.",
			run:    siteDelete, minArgs: 1, maxArgs: 1, flags: func(c *call) {
				c.boolFlag("files", "also delete the document root")
				c.boolFlag("yes", "confirm --files")
			}},
		{name: "site config get", args: siteArg, summary: "Print the nginx config and its hash", run: configGet, minArgs: 1, maxArgs: 1},
		{name: "site config set", args: siteArg + " --file FILE", summary: "Replace the nginx config after testing it", mutates: true,
			detail: "FILE may be - for standard input. Pass the hash from `site config get` as --if-match so an edit made meanwhile is not lost.",
			run:    configSet, minArgs: 1, maxArgs: 1, flags: func(c *call) {
				c.stringFlag("file", "file to read, - for standard input")
				c.stringFlag("if-match", "only write when the current config has this hash")
			}},
		{name: "site config backups", args: siteArg, summary: "List saved versions, also of a deleted site", run: configBackups, minArgs: 1, maxArgs: 1},
		{name: "site restore", args: siteArg, summary: "Bring back a saved config, also of a deleted site", mutates: true, run: siteRestore, minArgs: 1, maxArgs: 1, flags: func(c *call) {
			c.stringFlag("backup", "name from `site config backups`, newest different version by default")
			c.boolFlag("enable", "enable the site as well")
		}},
		{name: "site logs", args: siteArg, summary: "Print, filter, or count a website's log", run: siteLogs,
			detail: "Without filters it prints the last lines as they are. With one it searches the last 8 MB, newest first.", minArgs: 1, maxArgs: 1, flags: func(c *call) {
				c.boolFlag("error", "error log instead of access log")
				c.stringFlag("lines", "number of lines, 100 by default")
				c.stringFlag("status", "only this status, such as 502 or 5xx")
				c.stringFlag("contains", "only lines with this text, any case")
				c.stringFlag("since", "how far back, such as 30m, 6h, or 7d")
				c.stringFlag("group-by", "count per status, path, client, agent, or message instead of listing")
			}},
		{name: "site diagnose", args: siteArg, summary: "Find out why a website does not work", run: siteDiagnose, minArgs: 1, maxArgs: 1,
			detail: "Checks the config, the upstream or document root, and the certificate, then asks nginx for a page.\n" +
				"Read-only. Exits 1 when it finds a cause.",
			flags: func(c *call) { c.stringFlag("path", "page to ask for, / by default") }},
		{name: "site export-legacy", summary: "Refresh the old websites table before a downgrade", mutates: true,
			detail: "Older gosite versions keep vhost data in SQLite. Run this right before starting one.", run: siteExportLegacy},

		{name: "nginx test", summary: "Run nginx -t on the live config", run: nginxTest},
		{name: "nginx reload", summary: "Test, then reload nginx", mutates: true, run: nginxReload},
		{name: "nginx repair", summary: "Apply the automatic fixes for a config that fails its test", mutates: true,
			detail: "May comment out directives nginx rejects and swap missing certificates for the self-signed one.", run: nginxRepair},
		{name: "nginx config get", args: "global|default", summary: "Print nginx.conf or the default server", run: nginxConfigGet, minArgs: 1, maxArgs: 1},
		{name: "nginx config set", args: "global|default --file FILE", summary: "Replace nginx.conf or the default server after testing it", mutates: true,
			run: nginxConfigSet, minArgs: 1, maxArgs: 1, flags: func(c *call) {
				c.stringFlag("file", "file to read, - for standard input")
			}},

		{name: "ssl list", summary: "List certificates and when they expire", run: sslList, flags: func(c *call) {
			c.stringFlag("expiring", "only those expiring within this many days")
		}},
		{name: "ssl show", args: siteArg, summary: "Show the certificate of one website", run: sslShow, minArgs: 1, maxArgs: 1},
		{name: "ssl issue", args: siteArg, summary: "Get a Let's Encrypt certificate with certbot", mutates: true,
			detail: "Runs in the foreground and prints certbot's output. DNS must already point here and port 80 must be reachable.",
			run:    sslIssue, minArgs: 1, maxArgs: 1, flags: func(c *call) {
				c.boolFlag("all-names", "include the site's aliases")
				c.boolFlag("staging", "use the Let's Encrypt test environment")
			}},
		{name: "ssl import", args: siteArg + " --cert FILE --key FILE", summary: "Use a certificate you already have", mutates: true, run: sslImport, minArgs: 1, maxArgs: 1, flags: func(c *call) {
			c.stringFlag("cert", "PEM file with the certificate chain")
			c.stringFlag("key", "PEM file with the private key")
		}},

		{name: "cron list", summary: "List cron jobs", run: cronList},
		{name: "cron add", summary: "Add a cron job", args: "--name NAME --every min|hour|day|month --command COMMAND", mutates: true, run: cronAdd, flags: cronFlags},
		{name: "cron update", args: "ID", summary: "Change a cron job", mutates: true, run: cronUpdate, minArgs: 1, maxArgs: 1, flags: cronFlags},
		{name: "cron delete", args: "ID", summary: "Delete a cron job", mutates: true, run: cronDelete, minArgs: 1, maxArgs: 1},
		{name: "cron run", args: "ID", summary: "Run a cron job now and print its output", mutates: true, run: cronRun, minArgs: 1, maxArgs: 1},

		{name: "traffic", summary: "Compare requests and errors of all websites", run: runTraffic,
			detail: "Counted every 5 minutes by the panel server, so the last few minutes may be missing.", flags: func(c *call) {
				c.stringFlag("range", "1h, 6h, 24h, or 7d, 24h by default")
				c.stringFlag("sort", "requests, errors, or bytes, requests by default")
			}},

		{name: "mcp", summary: "Serve AI agents over the Model Context Protocol on stdin and stdout", run: runMCP,
			detail: "Meant to be started by the agent: docker exec -i gosite gosite mcp\n" +
				"Read-only unless --allow-changes is given. Even then every change is shown first and needs a second call.",
			flags: func(c *call) { c.boolFlag("allow-changes", "offer the tools that change the server") }},
		{name: "skill show", args: "[TOPIC]", summary: "Print the guide for AI agents", run: skillShow, maxArgs: 1},
		{name: "skill export", summary: "Write the guide as a skill folder, in tar format", run: skillExport,
			detail: "For agents that read skills from files: docker exec gosite gosite skill export | tar -xC ~/.agents/skills"},
	}
}

func repairFlag(c *call) {
	c.boolFlag("repair", "comment out directives nginx rejects instead of failing")
}

func cronFlags(c *call) {
	c.stringFlag("name", "job name")
	c.stringFlag("every", "min, hour, day, or month")
	c.stringFlag("command", "shell command")
}
