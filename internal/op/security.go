package op

// Security: run.sh's Fail2ban (4), Maldet (5) and Security (7) menus.

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/valolink/hestiascripts/internal/check"
	"github.com/valolink/hestiascripts/internal/check/box"
	"github.com/valolink/hestiascripts/internal/conf"
	"github.com/valolink/hestiascripts/internal/ioc"
)

const (
	f2bJail     = "/etc/fail2ban/jail.d/wordpress.conf"
	f2bFilter   = "/etc/fail2ban/filter.d/wordpress.conf"
	f2bScanJail = "/etc/fail2ban/jail.d/vl-scanner.conf"
	f2bScanFilt = "/etc/fail2ban/filter.d/vl-scanner.conf"
	f2bBaitJail = "/etc/fail2ban/jail.d/vl-bait.conf"
	f2bBaitFilt = "/etc/fail2ban/filter.d/vl-bait.conf"
	maldetConf  = "/usr/local/maldetect/conf.maldet"
	uuFile      = "/etc/apt/apt.conf.d/50unattended-upgrades"
	sshDropIn   = "/etc/ssh/sshd_config.d/00-hs-keys-only.conf"
	uuOriginSed = `[[:space:]]*"origin=Debian[^"]*,label=Debian";`
	// MaxAuthTries is left at sshd's default (6): an ssh agent offers each of
	// its keys as one try, so 3 locks out a legitimate client carrying a few
	// keys; fail2ban and key-only login already cover guessing.
	sshDropInText = `# hs: key-only SSH (hs op ssh-keys-only)\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitRootLogin prohibit-password\nAllowAgentForwarding no\nX11Forwarding no\n`
)

var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func repoFile(env *check.Env, rel string) (string, error) {
	p := env.RepoDir + "/" + rel
	if env.RepoDir == "" || !exists(env, p) {
		return "", fmt.Errorf("%s not found — is the hestiascripts checkout next to hs?", rel)
	}
	return p, nil
}

func jailValue(env *check.Env, key string) string {
	v, _ := conf.Get(readFile(env, f2bJail), conf.Opts{Section: "wordpress"}, key)
	return v
}

func jailField(key, label, help string, min, max int) Field {
	return Field{Key: key, Label: label, Kind: Number, Min: min, Max: max, Help: help,
		Current: func(_ context.Context, env *check.Env, _ Target) string { return jailValue(env, key) },
		Default: func(_ context.Context, env *check.Env, _ Target) string { return jailValue(env, key) }}
}

// keyLogins: root logins by key and by password in the journal (30 days).
func keyLogins(ctx context.Context, env *check.Env) (keys, passwords []string) {
	out, _ := env.Sys.Run(ctx, "journalctl", "--since=-30d", "--no-pager", "-o", "cat", "-u", "ssh", "-u", "sshd", "--grep", "Accepted (publickey|password) for root")
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(l, "Accepted publickey for root"):
			keys = append(keys, strings.TrimSpace(l))
		case strings.Contains(l, "Accepted password for root"):
			passwords = append(passwords, strings.TrimSpace(l))
		}
	}
	return
}

func init() {
	register(Op{
		ID: "f2b-wp-jail", Title: "Fail2ban WordPress jail", Section: "security", Risk: Change,
		Resolves: "fail2ban", Applies: summaryHas("no WordPress jail"),
		Note:    "Bans IPs that brute-force wp-login.php or xmlrpc.php: 10 failed logins or xmlrpc POSTs within an hour → banned for a day. Successful logins do not count. Never bans this box's own addresses.",
		How:     "`hs conf install` writes the filter and jail from templates/fail2ban/ (printing what changes, keeping previous files). An empty placeholder log in /var/log/nginx/domains keeps the log glob from matching nothing (fail2ban refuses to start then). `hs f2b repair` adds ignoreip for this box's own addresses — the nginx→apache hop is logged with them, and a wp-login flood once banned the server itself and 502'd every site (2026-07-05) — turns Hestia's per-ban mails off (they flooded the production inbox and stalled fail2ban's queue), and disables any jail whose log files do not exist here; each change is printed. `hs f2b reload` reloads, killing a stuck daemon after 3 s.",
		Undo:    "rm /etc/fail2ban/jail.d/wordpress.conf /etc/fail2ban/filter.d/wordpress.conf && hs f2b reload",
		Recheck: []string{"fail2ban"},
		Plan: func(_ context.Context, env *check.Env, _ Target, _ Values) ([]Step, error) {
			if !have(env, "fail2ban-client") {
				return nil, fmt.Errorf("fail2ban is not installed (Hestia installs it; check whether it was skipped)")
			}
			filter, err := repoFile(env, "templates/fail2ban/wordpress-filter.conf")
			if err != nil {
				return nil, err
			}
			jail, _ := repoFile(env, "templates/fail2ban/wordpress-jail.conf")
			return []Step{
				confInstall("the filter: failed wp-login.php POSTs (answer 200) and POSTs to xmlrpc.php", filter, f2bFilter),
				confInstall("the jail: 10 in 1 h → 24 h ban", jail, f2bJail),
				{Why: "the log glob must match at least one file", Argv: []string{"sh", "-c", "install -d /var/log/nginx/domains && touch /var/log/nginx/domains/wordpress-watch.log"}},
				{Why: "self-ban guard, quiet ban mails, jails without logs; config test", Argv: []string{self(), "f2b", "repair"}},
				{Why: "apply", Argv: []string{self(), "f2b", "reload"}},
				{Why: "the jail is live", Argv: []string{"timeout", "5", "fail2ban-client", "status", "wordpress"}},
			}, nil
		},
	})
	register(Op{
		ID: "f2b-scanner-jail", Title: "Fail2ban scanner jail", Section: "security", Risk: Change,
		Resolves: "fail2ban", Applies: func(r check.Result) bool {
			return strings.Contains(r.Summary, "no scanner jail") || strings.Contains(r.Summary, "no bait jail")
		},
		Note:    "Bans addresses that hammer the sites with vulnerability probes: 40 non-asset 404s or gateway errors within 5 minutes → web ports closed to them for an hour, doubling on repeats up to a week; 3 requests for secret files (.env, keys, config dumps) within 10 minutes → a day. SSH and the panel are never part of the ban, and these bans never escalate through recidive.",
		How:     "`hs conf install` writes the filters and jails from templates/fail2ban/vl-scanner-*.conf and vl-bait-*.conf (printing what changes, keeping previous files). The bait filter counts requests for secret files whatever the answer, because a scanner that overloads the site gets 504s and redirects (web1 2026-11-30). The scanner filter counts 403/404/444 and 502/503/504 answers to anything that is not a static asset, from the per-domain access logs in /var/log/apache2/domains (nginx and Apache both log the client there); Googlebot, bingbot, Applebot, Uptime Kuma and EngineLink's probes are ignored, and so is a page's own script asking for a path under the page (https Referer /kassa/ → /kassa/undefinedwc/…, a broken relative URL that banned energiatuote.fi shoppers mid-checkout). The jail bans on http,https only, and its [recidive] stanza keeps scanner bans out of the all-ports recidive jail, so a false positive can cost a visitor an hour of the websites but never anyone's SSH. `hs f2b repair` adds this box's own addresses to ignoreip and runs the config test; `hs f2b reload` applies.",
		Undo:    "rm " + f2bScanJail + " " + f2bScanFilt + " " + f2bBaitJail + " " + f2bBaitFilt + " && hs f2b reload",
		Recheck: []string{"fail2ban"},
		Plan: func(_ context.Context, env *check.Env, _ Target, _ Values) ([]Step, error) {
			if !have(env, "fail2ban-client") {
				return nil, fmt.Errorf("fail2ban is not installed (Hestia installs it; check whether it was skipped)")
			}
			filter, err := repoFile(env, "templates/fail2ban/vl-scanner-filter.conf")
			if err != nil {
				return nil, err
			}
			jail, _ := repoFile(env, "templates/fail2ban/vl-scanner-jail.conf")
			baitFilter, err := repoFile(env, "templates/fail2ban/vl-bait-filter.conf")
			if err != nil {
				return nil, err
			}
			baitJail, _ := repoFile(env, "templates/fail2ban/vl-bait-jail.conf")
			return []Step{
				confInstall("the filter: non-asset 403/404/444 and 502/503/504 answers", filter, f2bScanFilt),
				confInstall("the jail: 40 in 5 min → web ports banned 1 h, doubling", jail, f2bScanJail),
				confInstall("the bait filter: requests for secret files, any answer", baitFilter, f2bBaitFilt),
				confInstall("the bait jail: 3 in 10 min → web ports banned 1 day, doubling", baitJail, f2bBaitJail),
				{Why: "self-ban guard, jails without logs; config test", Argv: []string{self(), "f2b", "repair"}},
				{Why: "apply", Argv: []string{self(), "f2b", "reload"}},
				{Why: "the jail is live", Argv: []string{"timeout", "5", "fail2ban-client", "status", "vl-scanner"}},
				{Why: "the bait jail is live", Argv: []string{"timeout", "5", "fail2ban-client", "status", "vl-bait"}},
			}, nil
		},
	})
	register(Op{
		ID: "f2b-restart", Title: "Repair and restart Fail2ban", Section: "security", Risk: Change,
		Resolves: "fail2ban", Applies: func(r check.Result) bool {
			return strings.Contains(r.Summary, "unresponsive") || strings.Contains(r.Summary, "own addresses")
		},
		Note:    "Applies the repairs, then restarts. In-memory bans are lost; jails refill from the logs.",
		How:     "`hs f2b repair`: self-ban guard in the WordPress jail, Hestia's per-ban mails off (ban-only action — the bans are the same), the xmlrpc line and failed-only wp-login counting in an old filter, jails whose logs are missing disabled (jail.local sections in place, others by a jail.d/zzz-disable-<jail>.conf override); every change printed with its backup. `hs f2b restart`: systemctl restart, and if that does not return in 3 s the daemon's queue is stuck (a mail action blocked on SMTP) — it is killed and started again.",
		Undo:    "Restore the files listed as “previous file kept”.",
		Recheck: []string{"fail2ban"},
		Plan: func(_ context.Context, env *check.Env, _ Target, _ Values) ([]Step, error) {
			if !have(env, "fail2ban-client") {
				return nil, fmt.Errorf("fail2ban is not installed")
			}
			return []Step{
				{Why: "repairs and config test", Argv: []string{self(), "f2b", "repair"}},
				{Why: "restart (bounded)", Argv: []string{self(), "f2b", "restart"}},
			}, nil
		},
	})
	register(Op{
		ID: "f2b-jail-limits", Title: "Fail2ban WordPress jail limits", Section: "security", Risk: Change,
		Note: "How many failed logins, within what window, earn how long a ban.",
		How:  "`hs conf set` changes maxretry, findtime and bantime in the [wordpress] section of " + f2bJail + " (before → after printed, previous file kept); `hs f2b reload` applies them.",
		Undo: "Run it again with the previous values (shown as “now”).",
		Fields: []Field{
			jailField("maxretry", "Attempts before a ban", "Failed POSTs to wp-login.php / xmlrpc.php counted per IP.", 1, 1000),
			jailField("findtime", "Window (seconds)", "Attempts older than this stop counting. 3600 catches slow, paced guessing.", 60, 604800),
			jailField("bantime", "Ban (seconds)", "86400 = a day.", 60, 31536000),
		},
		Recheck: []string{"fail2ban"},
		Plan: func(_ context.Context, env *check.Env, _ Target, v Values) ([]Step, error) {
			if !exists(env, f2bJail) {
				return nil, fmt.Errorf("the WordPress jail is not set up — Fail2ban WordPress jail first")
			}
			if jailValue(env, "maxretry") == v["maxretry"] && jailValue(env, "findtime") == v["findtime"] && jailValue(env, "bantime") == v["bantime"] {
				return nil, nil
			}
			return []Step{
				confSet("the limits", f2bJail, conf.Opts{Section: "wordpress", Style: conf.INI}, "maxretry", v["maxretry"], "findtime", v["findtime"], "bantime", v["bantime"]),
				{Why: "apply", Argv: []string{self(), "f2b", "reload"}},
			}, nil
		},
	})

	register(Op{
		ID: "maldet-install", Title: "Install Maldet (Linux Malware Detect)", Section: "security", Risk: Change,
		Resolves: "maldet", Applies: summaryHas("not installed"),
		Note:    "rfxn's installer, plus ed and inotify-tools, which its monitor mode needs (missing on four boxes in the fleet sweep).",
		How:     "apt installs ed and inotify-tools; the current release tarball is downloaded to /usr/local/src and its install.sh run (it installs to /usr/local/maldetect, adds a daily cron and the maldet service); the source is removed. Configure alerts afterwards — they stay detect-only.",
		Undo:    "/usr/local/maldetect/uninstall.sh (or remove /usr/local/maldetect, /etc/cron.daily/maldet and the maldet service).",
		Recheck: []string{"maldet"},
		Plan: func(_ context.Context, env *check.Env, _ Target, _ Values) ([]Step, error) {
			return []Step{
				aptInstall("what maldet's monitor mode needs", "ed", "inotify-tools"),
				{Why: "download", Argv: []string{"sh", "-c", "cd /usr/local/src && wget -q -O maldetect-current.tar.gz https://www.rfxn.com/downloads/maldetect-current.tar.gz && tar -xzf maldetect-current.tar.gz"}},
				{Why: "install", Argv: []string{"sh", "-c", "cd \"$(find /usr/local/src -maxdepth 1 -name 'maldetect-[0-9]*' -type d | head -1)\" && bash install.sh"}},
				{Why: "tidy", Argv: []string{"sh", "-c", "rm -rf /usr/local/src/maldetect-[0-9]* /usr/local/src/maldetect-current.tar.gz"}},
				{Why: "check", Argv: []string{"/usr/local/maldetect/maldet", "--version"}},
			}, nil
		},
	})
	register(Op{
		ID: "maldet-alerts", Title: "Maldet alerts (detect-only)", Section: "security", Risk: Change,
		Note: "Hits are mailed and left in place — never quarantined or cleaned automatically. LMD's signatures false-positive on legitimate WordPress files, and an unattended quarantine can pull a file from under PHP mid-update and take a customer site down at any hour. Review the alert, then `maldet -q SCANID` on purpose (`maldet -s SCANID` restores).",
		How:  "`hs conf set` in " + maldetConf + ": email_alert=\"1\", email_addr, quarantine_hits=\"0\", quarantine_clean=\"0\" — before → after printed, previous file kept.",
		Undo: "Set email_alert=\"0\" the same way.",
		Fields: []Field{{Key: "email", Label: "Alert address", Kind: Text, Pattern: emailRe,
			Current: func(_ context.Context, env *check.Env, _ Target) string {
				v, _ := conf.Get(readFile(env, maldetConf), conf.Opts{}, "email_addr")
				return v
			},
			Default: func(_ context.Context, env *check.Env, _ Target) string {
				v, _ := conf.Get(readFile(env, maldetConf), conf.Opts{}, "email_addr")
				if v == "you@domain.com" {
					return ""
				}
				return v
			}}},
		Recheck: []string{"maldet"},
		Plan: func(_ context.Context, env *check.Env, _ Target, v Values) ([]Step, error) {
			if !exists(env, maldetConf) {
				return nil, fmt.Errorf("maldet is not installed")
			}
			return []Step{confSet("alert, detect only", maldetConf, conf.Opts{Style: conf.Shell},
				"email_alert", "1", "email_addr", v["email"], "quarantine_hits", "0", "quarantine_clean", "0")}, nil
		},
	})
	register(Op{
		ID: "maldet-scan", Title: "Scan every site for malware now", Section: "security", Risk: Change,
		Resolves: "maldet", Applies: summaryHas("never completed a scan"),
		Note: "Minutes of CPU and disk on a box with many sites; output streams here. Detect-only: nothing is moved (unless someone turned quarantine on — the plan shows the setting).",
		How:  "`maldet -a /home/?/web/?/public_html` — maldet expands the ? wildcards itself, so every site is one scan (run.sh passed a shell glob, and maldet scanned only the first path). The report is under /usr/local/maldetect/sess/; `maldet --report SCANID` shows it again.",
		Undo: "Nothing changes on disk except maldet's own report.",
		Plan: func(_ context.Context, env *check.Env, _ Target, _ Values) ([]Step, error) {
			if !exists(env, "/usr/local/maldetect/maldet") {
				return nil, fmt.Errorf("maldet is not installed")
			}
			q, _ := conf.Get(readFile(env, maldetConf), conf.Opts{}, "quarantine_hits")
			why := "detect-only (quarantine_hits=" + q + ")"
			if q == "1" {
				why = "WARNING: quarantine_hits=1 — hits WILL be moved out of the sites (Maldet alerts puts it back to detect-only)"
			}
			return []Step{{Why: why, Argv: []string{"/usr/local/maldetect/maldet", "-a", "/home/?/web/?/public_html"}}}, nil
		},
	})

	register(Op{
		ID: "unattended", Title: "Automatic security updates", Section: "security", Risk: Change,
		Resolves: "updates.unattended",
		Note:     "unattended-upgrades applying Debian security updates, PHP's patch releases from packages.sury.org and nginx from nginx.org every night at 01:00–01:30 UTC. Apache (also from Sury), MariaDB and Hestia wait for the monthly update round.",
		How: "apt installs unattended-upgrades and apt-listchanges if missing. `hs conf install` writes /etc/apt/apt.conf.d/20auto-upgrades from templates/apt/ (the two lines `dpkg-reconfigure -plow unattended-upgrades` would write — no dialog). The scope is the Debian origin line in 50unattended-upgrades: security-only comments it out with `//`, all uncomments it (sed). " +
			"PHP from Sury: " + box.SuryUUFile + " adds the origin deb.sury.org and holds back apache2* and the two Apache modules Sury builds (same origin; Debian's libapache2-mod-fcgid is not touched) — within a PHP version Sury ships upstream's patch releases, and 8.3 now gets security fixes only; a new PHP version is a separate package and never arrives this way. " +
			"nginx from nginx.org: " + box.NginxUUFile + " adds the origin nginx (label nginx); the package tests the config and then swaps the binary in place (USR2), so no connection drops, and a failed test leaves the old binary running (check updates.nginx-binary). " +
			box.KeepConfigFile + " sets dpkg's --force-confdef --force-confold: unattended-upgrades otherwise skips any package that ships a new version of a config file changed here (web1: every php8.3-* package, because of php-fpm.conf), and dpkg keeps the local file — for manual apt runs too. The same file sets MinimalSteps \"false\": one dpkg run, so php-fpm restarts once or twice instead of once per extension. " +
			"Two systemd drop-ins move apt-daily-upgrade.timer to 01:00 UTC (+ up to 30 min) and refresh the package lists just before the upgrade, so a fix published in the evening is installed that night. The last step is unattended-upgrade's own --dry-run: what the next run will install.",
		Undo: "systemctl disable --now apt-daily-upgrade.timer, or set both lines in 20auto-upgrades to \"0\". PHP from Sury / nginx: run again with php=debian / nginx=manual (the file is moved to " + swapMovedDir + "/<date>/). Night time: rm -r /etc/systemd/system/apt-daily-upgrade.{timer,service}.d/hs-*.conf && systemctl daemon-reload.",
		Fields: []Field{{Key: "scope", Label: "Apply", Kind: Choice,
			Current: func(ctx context.Context, env *check.Env, _ Target) string { return box.UnattendedScope(ctx, env) },
			Choices: func(context.Context, *check.Env, Target) [][2]string {
				return [][2]string{{"security", "security updates only"}, {"all", "all Debian updates — can restart PHP, nginx, MariaDB unattended"}}
			}}, {Key: "php", Label: "PHP", Kind: Choice,
			Help: "Sury's PHP patch releases restart php-fpm for a second or two when they install.",
			Current: func(_ context.Context, env *check.Env, _ Target) string {
				switch {
				case !box.SuryPHP(env):
					return "not from Sury"
				case box.SuryUnattended(env):
					return "sury"
				}
				return "debian"
			},
			Default: func(context.Context, *check.Env, Target) string { return "sury" },
			Choices: func(context.Context, *check.Env, Target) [][2]string {
				return [][2]string{{"sury", "PHP's patch releases from packages.sury.org too (Apache held back)"}, {"debian", "Debian's origins only — PHP waits for a manual upgrade"}}
			}}, {Key: "nginx", Label: "nginx", Kind: Choice,
			Help: "nginx.org's package swaps the binary in place after a config test: no dropped connections.",
			Current: func(_ context.Context, env *check.Env, _ Target) string {
				switch {
				case !box.NginxOrg(env):
					return "not from nginx.org"
				case box.NginxUnattended(env):
					return "auto"
				}
				return "manual"
			},
			Default: func(context.Context, *check.Env, Target) string { return "auto" },
			Choices: func(context.Context, *check.Env, Target) [][2]string {
				return [][2]string{{"auto", "nginx's releases from nginx.org too"}, {"manual", "nginx waits for a manual upgrade"}}
			}}},
		Recheck: []string{"updates.unattended"},
		Plan: func(ctx context.Context, env *check.Env, _ Target, v Values) ([]Step, error) {
			var tpl [6]string
			for i, f := range []string{"20auto-upgrades", "52unattended-upgrades-sury", "apt-daily-upgrade-night.conf", "apt-daily-upgrade-refresh.conf", "53unattended-upgrades-nginx", "51unattended-upgrades-keep-config"} {
				p, err := repoFile(env, "templates/apt/"+f)
				if err != nil {
					return nil, err
				}
				tpl[i] = p
			}
			var steps []Step
			if !box.PkgInstalled(ctx, env.Sys, "unattended-upgrades") {
				steps = append(steps, aptUpdate(), aptInstall("the package", "unattended-upgrades", "apt-listchanges"))
			}
			steps = append(steps, confInstall("run daily", tpl[0], "/etc/apt/apt.conf.d/20auto-upgrades"),
				confInstall("keep locally changed config files (else a package with one is skipped)", tpl[5], box.KeepConfigFile))
			switch cur := box.UnattendedScope(ctx, env); {
			case v["scope"] == "security" && cur == "security-only", v["scope"] == "all" && cur == "all":
				// scope already right
			case v["scope"] == "security":
				steps = append(steps, Step{Why: "security only: comment out the plain Debian origin", Argv: []string{"sed", "-i", `s|^\(` + uuOriginSed + `\)$|//\1|`, uuFile}})
			default:
				steps = append(steps, Step{Why: "all Debian updates: uncomment the plain Debian origin", Argv: []string{"sed", "-i", `s|^//\(` + uuOriginSed + `\)$|\1|`, uuFile}})
			}
			moveAway := func(why, file string) Step {
				dest := swapMovedDir + "/" + env.Sys.Now().Format("20060102")
				return Step{Why: why, Argv: []string{"sh", "-c", `install -d -m 700 "$1" && mv -n -v -- ` + file + ` "$1/"`, "sh", dest}}
			}
			switch {
			case v["php"] == "sury" && box.SuryPHP(env):
				steps = append(steps, confInstall("PHP from packages.sury.org, Apache held back", tpl[1], box.SuryUUFile))
			case v["php"] != "sury" && exists(env, box.SuryUUFile):
				steps = append(steps, moveAway("PHP waits for a manual upgrade: move the Sury file out of apt.conf.d", box.SuryUUFile))
			}
			switch {
			case v["nginx"] == "auto" && box.NginxOrg(env):
				steps = append(steps, confInstall("nginx from nginx.org", tpl[4], box.NginxUUFile))
			case v["nginx"] != "auto" && exists(env, box.NginxUUFile):
				steps = append(steps, moveAway("nginx waits for a manual upgrade: move the nginx file out of apt.conf.d", box.NginxUUFile))
			}
			const timerD, serviceD = "/etc/systemd/system/apt-daily-upgrade.timer.d", "/etc/systemd/system/apt-daily-upgrade.service.d"
			return append(steps,
				Step{Why: "systemd drop-in directories", Argv: []string{"install", "-d", "-m", "755", timerD, serviceD}},
				confInstall("upgrade at 01:00–01:30 UTC", tpl[2], timerD+"/hs-night.conf"),
				confInstall("refresh package lists just before it", tpl[3], serviceD+"/hs-refresh.conf"),
				Step{Argv: []string{"systemctl", "daemon-reload"}},
				Step{Why: "origins now", Argv: []string{"sh", "-c", `grep -hn 'origin=' ` + uuFile + ` /etc/apt/apt.conf.d/5[1-9]*unattended* 2>/dev/null; exit 0`}},
				Step{Why: "the timers that run it", Argv: []string{"systemctl", "enable", "--now", "apt-daily.timer", "apt-daily-upgrade.timer"}},
				Step{Argv: []string{"systemctl", "list-timers", "--no-pager", "apt-daily*"}},
				// Enabling the timers can start apt-daily.service at once
				// (hzdemolink 2026-10-21); its apt lock made the dry run print nothing.
				// alavus: it was still "activating" when first asked.
				Step{Why: "what the next run will install (dry run, changes nothing)", Argv: []string{"sh", "-c", "sleep 2; for i in $(seq 60); do case $(systemctl is-active apt-daily.service) in active|activating|deactivating) sleep 2 ;; *) break ;; esac; done; unattended-upgrade --dry-run -v 2>&1 | grep -E '^(Allowed origins|Initial blacklist|Packages that will be upgraded|No packages found)|[Ll]ock|ERROR'; exit 0"}},
			), nil
		},
	})
	register(Op{
		ID: "ssh-keys-only", Title: "SSH: keys only, no passwords", Section: "security", Risk: Destructive,
		Resolves: "ssh.auth",
		Note:     "Refused unless root has authorized keys and has logged in with one in the last 30 days — and not if this session came in with a password. Keep this session open until a NEW key login works.",
		How:      "A drop-in, " + sshDropIn + " (PasswordAuthentication no, KbdInteractiveAuthentication no, PermitRootLogin prohibit-password, AllowAgentForwarding no, X11Forwarding no), is read before every other sshd_config.d file, so a cloud image's `PasswordAuthentication yes` there cannot override it (run.sh edited sshd_config, which those drop-ins silently beat). `sshd -t` must accept the config before `systemctl reload ssh`; open sessions are not affected. The last step prints the effective settings from `sshd -T`.",
		Undo:     "rm " + sshDropIn + " && systemctl reload ssh (from the open session, or the provider's console).",
		Recheck:  []string{"ssh.auth"},
		Plan: func(ctx context.Context, env *check.Env, _ Target, _ Values) ([]Step, error) {
			ak := readFile(env, "/root/.ssh/authorized_keys")
			n := len(regexp.MustCompile(`(?m)^\s*(ssh-(ed25519|rsa|dss)|ecdsa-sha2-\S+|sk-\S+)\s`).FindAllString(ak, -1))
			if n == 0 {
				return nil, fmt.Errorf("refused: /root/.ssh/authorized_keys holds no key — this would lock root out")
			}
			keys, pws := keyLogins(ctx, env)
			if len(keys) == 0 {
				return nil, fmt.Errorf("refused: no root login with a key in the last 30 days of the journal — log in with your key once, then try again")
			}
			if c := strings.Fields(os.Getenv("SSH_CONNECTION")); len(c) >= 2 {
				for _, p := range pws {
					if strings.Contains(p, "from "+c[0]+" port "+c[1]) {
						return nil, fmt.Errorf("refused: this session logged in with a password (%s)", p)
					}
				}
			}
			if !strings.Contains(readFile(env, "/etc/ssh/sshd_config"), "sshd_config.d/*.conf") {
				return nil, fmt.Errorf("sshd_config does not Include sshd_config.d/*.conf — edit it by hand")
			}
			evidence := fmt.Sprintf("preflight: %d key(s) in /root/.ssh/authorized_keys; last key login: %s", n, keys[len(keys)-1])
			return []Step{
				{Why: evidence + "\nthe drop-in", Argv: []string{"sh", "-c", "printf '" + sshDropInText + "' > " + sshDropIn + " && cat " + sshDropIn}},
				{Why: "sshd accepts the config", Argv: []string{"sshd", "-t"}},
				{Why: "apply (open sessions stay)", Argv: []string{"systemctl", "reload", "ssh"}},
				{Why: "effective settings", Argv: []string{"sh", "-c", "sshd -T | grep -E '^(passwordauthentication|kbdinteractiveauthentication|pubkeyauthentication) '"}},
			}, nil
		},
	})
	register(Op{
		ID: "shell-history", Title: "Shell history: timestamps, no leading-space commands", Section: "security", Risk: Change,
		Note: "A command typed with a leading space is not saved — the way to keep a secret you must type out of history — and every entry gets a timestamp, so history can answer \"when\" after an incident. For logins from now on.",
		How:  "`hs conf install` writes templates/profile/hs-history.sh to /etc/profile.d/hs-history.sh (HISTCONTROL=ignoreboth, HISTTIMEFORMAT, larger history). Login shells read it; existing sessions keep their settings.",
		Undo: "rm /etc/profile.d/hs-history.sh",
		Plan: func(_ context.Context, env *check.Env, _ Target, _ Values) ([]Step, error) {
			src, err := repoFile(env, "templates/profile/hs-history.sh")
			if err != nil {
				return nil, err
			}
			if readFile(env, src) == readFile(env, "/etc/profile.d/hs-history.sh") {
				return nil, nil
			}
			return []Step{confInstall("history settings for every login shell", src, "/etc/profile.d/hs-history.sh")}, nil
		},
	})
	register(Op{
		ID: "ssh-keys-accept", Title: "Accept the current authorized SSH keys", Section: "security", Risk: Change,
		Resolves: "ssh.authorized-keys", Applies: summaryHas("none reviewed"),
		Note:    "Records the fingerprint of every authorized_keys line on the box as reviewed. From then on a key nobody accepted is a finding (and a watch alert). Read the list in the plan first — accept only keys you recognise.",
		How:     "Writes " + box.AcceptedKeys + " (root, 600): one line per key, `fingerprint file comment`, from `ssh-keygen -lf` of /root/.ssh and /home/*/.ssh authorized_keys files. Nothing in the key files changes.",
		Undo:    "rm " + box.AcceptedKeys + " (the check then asks for a review again).",
		Recheck: []string{"ssh.authorized-keys"},
		Plan: func(ctx context.Context, env *check.Env, _ Target, _ Values) ([]Step, error) {
			keys := box.AuthorizedKeys(ctx, env)
			if len(keys) == 0 {
				return nil, fmt.Errorf("no authorized keys found")
			}
			args := []string{"sh", "-c", `install -d -m 700 /etc/hs && umask 077 && printf '%s\n' "$@" > ` + box.AcceptedKeys + ` && cat ` + box.AcceptedKeys, "sh"}
			var list []string
			for _, k := range keys {
				args = append(args, k.Fingerprint+" "+k.File+" "+k.Comment)
				list = append(list, k.File+"  "+k.Fingerprint+"  "+k.Comment)
			}
			return []Step{{Why: "accepting:\n" + strings.Join(list, "\n"), Argv: args}}, nil
		},
	})
	register(Op{
		ID: "ssh-private-key-allow", Title: "Allow an automation key on this server", Section: "security", Risk: Change,
		Note: "For a key that must live here (a deploy or backup key with a narrow purpose) — not for a personal key.",
		How:  "Appends the path to " + box.AllowedPrivate + "; the private-key check skips it.",
		Undo: "Remove the line from " + box.AllowedPrivate + ".",
		Fields: []Field{{Key: "path", Label: "Key file", Kind: Choice,
			Choices: func(_ context.Context, env *check.Env, _ Target) [][2]string {
				var out [][2]string
				for _, p := range box.PrivateKeys(env) {
					out = append(out, [2]string{p, ""})
				}
				return out
			}}},
		Recheck: []string{"ssh.private-keys"},
		Plan: func(_ context.Context, _ *check.Env, _ Target, v Values) ([]Step, error) {
			return []Step{{Why: "allow " + v["path"], Argv: []string{"sh", "-c", `install -d -m 700 /etc/hs && echo "$1" >> ` + box.AllowedPrivate + ` && cat ` + box.AllowedPrivate, "sh", v["path"]}}}, nil
		},
	})
	register(Op{
		ID: "maldet-signatures", Title: "Teach maldet the known webshell", Section: "security", Risk: Change,
		Note: "maldet scanned the compromised boxes daily from June and found nothing: its signatures did not know the webshell. This adds each webshell marker from the indicator list as a custom signature.",
		How:  "Appends `<hex of the marker>:{HEX}php.webshell.<n>` lines to /usr/local/maldetect/sigs/custom.hex.dat (maldet's own custom-signature file, kept across its signature updates) for each marker not already there. The next scan (or monitor mode) uses them.",
		Undo: "Remove the lines from /usr/local/maldetect/sigs/custom.hex.dat.",
		Plan: func(_ context.Context, env *check.Env, _ Target, _ Values) ([]Step, error) {
			const f = "/usr/local/maldetect/sigs/custom.hex.dat"
			if !exists(env, "/usr/local/maldetect/maldet") {
				return nil, fmt.Errorf("maldet is not installed")
			}
			cur := readFile(env, f)
			var lines []string
			for i, m := range ioc.Load(readFile(env, ioc.LocalPath)).Of("marker") {
				h := hex.EncodeToString([]byte(m.Value))
				if !strings.Contains(cur, h) {
					lines = append(lines, fmt.Sprintf("%s:{HEX}php.webshell.valolink.%d", h, i+1))
				}
			}
			if len(lines) == 0 {
				return nil, nil
			}
			return []Step{{Why: "custom signatures for the webshell markers", Argv: append([]string{"sh", "-c", `printf '%s\n' "$@" >> ` + f + ` && tail -n ` + fmt.Sprint(len(lines)) + ` ` + f, "sh"}, lines...)}}, nil
		},
	})
}
