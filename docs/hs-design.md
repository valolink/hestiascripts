# `hs` — design

Status: agreed direction, 2026-09-24. Replaces `run.sh` + `setup/` and absorbs `hestia-streamer`.

## Why

`run.sh` grew one menu item per component we installed, and its status column answers the easiest question available — *is it installed* — so a box can be all green while broken (kuumalahde 2026-08-28: fail2ban green, every ban failing, no iptables). The checks that find real faults live elsewhere, and the same facts are computed four times:

| Where | Question it answers | Consumer |
|---|---|---|
| `setup/status.sh` | installed? | the menu's ticks |
| `v-server-setup-status.sh` | installed? (again, as JSON) | EngineLink Setup tab |
| `v-server-audit.sh` (19 checks) | does it work? | menu 15, fleet sweeps |
| `v-server-health.sh` | backups / services / disk / mail queue | EngineLink daily health |

Meanwhile the work actually done on these boxes — sites, backups, restore, reboot — is not in the menu at all.

## Decisions

- **Go + Bubble Tea** (`bubbletea`, `bubbles`, `lipgloss`, `huh`). Same language as the streamer, one static binary, nothing to install on Debian 12.
- **One binary `hs`**: TUI, CLI and the streamer (`hs serve`). One version, one deploy.
- **Sites cover every Hestia user on the box**, not just ones we manage.
- **One check engine.** The TUI, the CLI, EngineLink and cron all read the same results.
- **Bash v-scripts stay** as actions until porting one earns its keep. `v-wp-staging-create`, `v-restore-restic`, `v-wp-clone-site` are production-tested; rewriting them is risk without payoff.

## Status model

Every check returns:

```go
type Result struct {
    ID        string    // "firewall.rules", "site.alavusikkunat.fi.ssl"
    Section   string    // overview grouping: backups, security, ...
    Subject   string    // "" for box-level, else user or domain
    State     State     // OK | Configured | Warn | Fail | Unknown | NA
    Summary   string    // one line: "restic snapshot 3h ago for 6/6 users"
    Evidence  []string  // what was measured, raw enough to trust
    Why       string    // why it matters (non-OK only)
    Fix       *Fix      // suggested action: an hs command or shell line
    CheckedAt time.Time
    TTL       time.Duration // evidence older than this degrades OK → Configured
}
```

| State | Means | Colour |
|---|---|---|
| **OK** | a *functional* probe passed within TTL — the thing was seen working | green |
| **Configured** | installed and configured, not proven working (or proof went stale) | neutral |
| **Warn** | works but degraded / risky | yellow |
| **Fail** | broken or dangerous | red |
| **Unknown** | the check could not run (timeout, missing tool, no network) | grey — **never counts as green** |
| **NA** | does not apply to this box | hidden |

Rules:

1. **Green requires evidence of function, not presence.** A check that can only prove presence caps at Configured.
2. **Roll-ups are the worst child**, shown as counts (`2 FAIL · 5 WARN · 31 OK · 3 ?`), never a lone tick.
3. **Staleness is a state change**: an OK whose `CheckedAt + TTL` has passed renders as Configured with "last proven 9 d ago".
4. **Every non-OK carries Why + Fix.** The Overview is literally the list of non-OK results, worst first — the audit becomes the home screen instead of menu 15.
5. **Probes are bounded** (`context.WithTimeout` per check, defaults 5 s, per-check override) and **read-only**. Checks never write; only actions do.

### What earns green (initial catalogue)

Sources noted so nothing from the existing scripts is lost.

| Area | Check | OK when | From |
|---|---|---|---|
| Firewall | rules | `iptables` present, ≥ 5 rules, `hestia-iptables` active | audit |
| Fail2ban | bans | daemon active, WP jail present, no ban-action errors since daemon start, ≥ 1 successful ban since start (else Configured) | audit, status |
| SSH | auth | `PasswordAuthentication no` (effective `sshd -T`, not the file) | status |
| Updates | security | unattended-upgrades security-only, no pending security updates > 7 d, no reboot-required > 7 d | audit, status |
| Hestia | version | installed == latest (network Unknown ≠ OK) | status |
| Hestia | conf drift | no `*_SYSTEM` naming a purged package | setup-status, audit |
| Services | units | no failed units; core services active | audit, health |
| Backups | restic nightly | snapshot < 26 h for **every** user with data | health, audit |
| Backups | hourly DB | `db-hourly` snapshot < 2 h per DB user | new |
| Backups | restorable | `make-restore-script --check` (or repo open + key present) within 30 d | new |
| Backups | guard | guard ran < 26 h, exit 0 | new |
| Disk | space + inodes | every mounted fs < 75 % (Warn) / 90 % (Fail) | audit (root-only in status) |
| Memory | FPM ceiling | Σ `pm.max_children` × avg worker RSS < RAM | memory |
| Redis | health | PING, maxmemory + policy set, flush-scan share < threshold, keyspace bounded | audit, status |
| Redis | per-site | every WP site with the drop-in has a unique prefix and `WP_REDIS_DISABLE_GROUP_FLUSH` | audit |
| PHP | versions | no EOL PHP in use; OpCache ≥ 256 MB on used versions | audit, status |
| MariaDB | buffer | buffer pool hit rate ≥ 99 % | memory |
| Web | templates | repo templates installed **byte-identical**, `nginx -t` OK, intended domains assigned | status, audit |
| Web | cache headers | drop-in present and identical to repo | new |
| Mail | delivery | a delivery (`status=sent`) in the postfix log within 7 d, queue below threshold | health, audit |
| Maldet | scans | installed, last scan < 8 d, no unquarantined hits | status |
| Netdata | posture | running, tuned profile, :19999 **not** reachable externally | status, CLAUDE.md |
| hs | self | binary version == repo HEAD, streamer answering locally with the token | status |
| **Site** | reachable | HTTP 200 (or expected redirect) on the site's own URL | new |
| **Site** | SSL | cert valid > 14 d | audit |
| **Site** | core integrity | `wp core verify-checksums` clean (would have caught the alavus webshell) | new |
| **Site** | hardening | no PHP executes in `uploads/`, no `.sql`/`.zip`/`debug.log` reachable in docroot | audit (partial), new |
| **Site** | updates | no plugin with a pending security update > 7 d; core current | new |
| **Site** | backup | covered by the user's restic check | derived |
| **Site** | debug | `WP_DEBUG` off on production sites; `debug.log` < 50 MB | new (alavus: 11.8 GB) |

Slow per-site checks (WP-CLI ≈ 1–3 s/site) run in the background and are cached — see *State*.

## Information architecture

```
hs — hzweb1                                   2 FAIL · 5 WARN · 31 OK · 3 ?
───────────────────────────────────────────────────────────────────────────
  o  Overview      every non-OK result, worst first, each with Why + Fix
  s  Sites         all domains, all users → per-site screen
  b  Backups       restic per user, hourly DB, guard, restore, DR script
  x  Security      firewall, fail2ban, SSH, maldet, updates, hardening
  p  Performance   PHP-FPM profiles + ceiling, OpCache, MariaDB, Redis, memory
  w  Web server    nginx/apache templates + assignments, cache headers
  m  Mail          relay, recipients, test send, queue
  n  Monitoring    netdata, streamer, EngineLink link
  y  System        packages, Hestia update, service cleanup, disk cleanup, reboot
  /  search actions and sites     ?  help     r  refresh     q  quit
```

- **Keyboard-first.** Single-letter sections, `/` fuzzy search over every action and site, `j/k`/arrows, `enter`, `esc` back. Mirrors EngineLink's `g`-prefix jumps; mouse is never required.
- **Every screen = its checks on top, its actions below.** A section's actions are the fixes for its checks plus its routine operations; the Overview's `Fix` jumps straight to the action.
- **Sites** — table of every web domain across every user: user, WP version, updates, cache template, Redis, last backup, SSL days, hardening. Filterable (`/`), sortable. Enter → site screen: info, update, cache flush, clone, staging create/teardown, fix permissions, restore (guided), template switch, Redis install, block PHP in uploads. Non-WP domains show the non-WP checks only.
- **Action flow** keeps what `run_action` got right: show the exact commands (or the v-script + args) → confirm → stream output in a viewport → exit code → re-run the affected checks. Destructive actions keep **typed confirmation** (domain name or hostname).
- **Dropped / merged from the old menu:** Netdata "open :19999 to an IP" (contradicts the streamer proxy design — replaced by a check that it's closed); duplicate Deploy (1 and 13→1); single-item menus folded into their section; SMTP stops being Resend-only (relay host/port/credentials generic, Resend a preset).

## CLI

Everything the TUI does is a subcommand, so EngineLink, cron and fleet sweeps call the same code:

```
hs                              TUI
hs check [--section S] [--site D] [--json] [--brief] [--refresh]
hs site list [--json]
hs site <domain> info|update|cache-flush|harden|...
hs backup status|run|restore|dr-script
hs serve                        the streamer (systemd unit)
hs self update                  git pull + install (replaces v-hestiascripts-update)
hs fix ID [SUBJECT] [--dry-run]  a finding's fix
hs op ID [--site D] k=v … [--dry-run]   an operation (run.sh's menus)
hs conf set|unset|install|get   config edits with before → after and backups
hs apt preview|repos            pending updates classified; failing repositories explained
hs f2b repair|reload|restart    fail2ban repairs, bounded reload
hs templates install            web templates, verified
hs version
```

Exit codes follow the audit: `2` any Fail, `1` any Warn, `0` otherwise (Unknown counts as Warn).

## Compatibility — what must not change

EngineLink depends on these; they stay as **thin wrappers** until EngineLink moves to `hs check --json`:

| Name | Contract | Wrapper |
|---|---|---|
| `v-server-health` | final non-empty stdout line = `{"backups":…,"services":…,"mailQueue":N,"disk":{"usedPct":N,"info":S}}`; exit 0 | `hs compat health` |
| `v-server-setup-status` | final line = the current JSON shape (streamer, wpcli, redis, fail2ban, maldet, netdata, security, smtp, phpFpmProfiles, opcache, mariadb, nginxTemplates, hestia, serviceDrift, restic, disk); exit 0 | `hs compat setup-status` |
| `v-server-audit` | text report, `--brief`, exit 2/1/0 | `hs check` |
| `v-hestiascripts-update` | detached install, exit 0 before restart | `hs self update` |
| `v-wp-*`, `v-server-backup-*` | unchanged — still bash, still symlinked | — |
| streamer HTTP | `/execute` (SSE, `event: exit`, allowlist), `/download`, `/upload`, `/netdata/alarms`, `/netdata/data`, `X-Streamer-Token`, port 8091 | `hs serve` (port of `main.go`, same handlers) |

Wrappers are golden-tested: the old script and the wrapper run on the same box and their JSON is diffed (field order aside) before the old script is deleted. A later EngineLink change can switch to the richer `hs check --json` (states + evidence + fixes) and retire the compat layer.

## State

`/var/lib/hs/`, root 700:

- `results.json` — last result per check with `CheckedAt`. The TUI opens instantly on it and refreshes in the background; stale entries render with their age.
- `/etc/cron.d/hs` — `hs check --refresh --quiet` every 15 min (box checks) and hourly (per-site WP-CLI checks), so evidence is fresh when someone looks and EngineLink reads cached results within its 30 s budget.
- Evidence counters that need history (e.g. "a ban succeeded since daemon start") are derived from logs at check time, not stored — no second source of truth.

## Repo layout

```
cmd/hs/main.go
internal/check/        registry, Result, runner (bounded, parallel), state cache
internal/check/box/    firewall, fail2ban, backups, redis, …   (one file per area)
internal/check/site/   reachable, ssl, integrity, hardening, …
internal/hestia/       typed wrappers over v-list-* JSON (users, domains, dbs, conf)
internal/wp/           WP-CLI runner (per-user, timeouts, --skip-plugins where safe)
internal/action/       action registry: plan → confirm → exec (stream) → recheck
internal/serve/        streamer handlers (port of main.go)
internal/tui/          bubbletea models: overview, sites, site, section, runner, search
internal/compat/       health + setup-status JSON shapes
v-*.sh, setup-*.sh     unchanged bash actions
templates/             unchanged
```

`go.mod` at the repo root; `hs` built static (`CGO_ENABLED=0`) and committed like `hestia-streamer` is today, so boxes still deploy with `git pull` and no toolchain.

## Phases

Each phase is shippable on its own and leaves the old tooling working.

1. **Check engine, read-only.** Registry + state model + box checks ported from audit / status / setup-status / health / memory. `hs check`, `hs compat …`. Run beside the old scripts on every box and diff. *Done when* the compat JSON matches on all boxes and `hs check` finds everything `v-server-audit` finds.
2. **`hs serve`.** Port `main.go` handlers verbatim, same unit name/port/env file; swap the systemd `ExecStart`. *Done when* EngineLink's Operate/Setup/health flows pass against it on one box, then fleet.
3. **TUI, read-only.** Overview, Sites (with per-site checks + cache), Backups, section screens showing checks. *Done when* it replaces `run.sh` for looking.
4. **Actions.** Registry with plan/confirm/stream/recheck. Wrap the v-scripts and `setup/*` functions first (exec, not rewrite); port a function to Go only when it needs rollback, validation or structured output (template install, php.ini edits, relay config). *Done when* every `run.sh` path and every root-shell script (`setup-restic-backup`, `v-restore-restic`, `make-restore-script`, `safe-reboot`) is reachable from `hs`.
5. **Retire** `run.sh`, `setup/`, `main.go`, `hestia-streamer`, the old status scripts. Update CLAUDE.md and `docs/submodules.md` in EngineLink.

## Phase 1 — status (2026-09-24)

Done: `hs check`, `hs compat health`, `hs compat setup-status` (commits `f1b829c`…). Stdlib only; tests run against `sys.Fake`.

Validated on **hzdemolink** (test binary in `/root/hs-test/`, `HS_REPO_DIR=/root/hestiascripts`, nothing installed):

- `compat setup-status` — identical to `v-server-setup-status` (sorted keys).
- `compat health` — identical to `v-server-health` as a set (user order differs: hs sorts, bash follows `v-list-users`); 1 s vs 11 s.
- `hs check` finds everything `v-server-audit` finds, plus what it could not see: postfix stopped with 59 queued (the relay line still read "configured"), restic registered but unscheduled, the three restic-enrolled users unreachable (Storage Box refusing the box's IP on :23 — tarballs had been masking it), 24/24 domains on unhardened proxy templates, PHP in `uploads/`, :19999 open.

Found along the way:

- **`v-server-health` builds the restic repo path wrong.** It concatenates `${RESTIC_REPO}${u}`; HestiaCP ≥ 1.10.4 stores `REPO` without the trailing slash (hzdemolink: `rclone:storagebox:hestia-hzhestia`), so it queries `…hestia-hzhestiavalolink`, fails, and reports the tarball age instead. hs joins as upstream does (`${REPO%/}/$user`). On a box where restic works, `hs compat health` will therefore report restic ages where the bash script reported tarball ages — confirm on a healthy restic box before swapping the wrapper in.
- **Restic probes are Storage Box logins.** Every freshness check is one SSH session per enrolled user. Probes run with `--retries 1 --low-level-retries 1` so hs can never add to a login ban, but a 15-minute cron would still be ~4 logins/user/hour. Phase 3's state cache must refresh restic results on a long TTL (≈ 6 h) independently of the fast box checks.

## Phases 2 and 3 — status (2026-09-24)

**Phase 2 — `hs serve`** (`3ac873b`). `main.go`'s five handlers ported to `internal/serve` with the allowlist, token gate and SSE framing unchanged. Run on hzdemolink at `127.0.0.1:8092` beside the live streamer: `/execute` output, refusals, status codes, Netdata proxies and `v-server-health` over SSE all matched. One fix: an output line over 64 KiB used to stop the scanner with the pipe undrained, so the script blocked and `event: exit` never came. **Not yet swapped** into the `hestia-streamer` unit — that is the phase 5 deploy.

**Phase 3 — read-only TUI** (`hs` with no arguments). Overview, Sites, a per-site screen and the section screens; keyboard only; detail pane with evidence / why / fix. Opens on `/var/lib/hs/results.json` (or `HS_STATE_DIR`), refreshes in the background — box checks first, then sites — and saves after each phase.

Engine additions: `Check.MinInterval` (restic 6 h, WP core checksums 6 h, WP updates 1 h — `r` respects them, `R` forces), `Check.Heavy` (at most 3 WP-CLI bootstraps at once), `Result.Data` for table columns, `check.Merge` for partial refreshes.

Site checks (`internal/check/site`), per domain of every user:

- **answers** — requests the site from the domain's own IP on this box (nginx does not listen on 127.0.0.1), follows redirects that stay on the site's hostnames, flags loops; plus a DNS lookup, so a stale copy whose DNS moved to another server reads as *not live here* instead of as an outage.
- **WordPress core** — `wp core verify-checksums`: added/altered files Fail, missing files Warn.
- **updates** — `plugin list --skip-update-check` + the `update_core` transient, so the check never refreshes WordPress's own transients (a write). Fresh as WordPress's last check.
- **debug** — `WP_DEBUG` on.
- WP-CLI always runs as the site's user (`runuser`), never root.

On hzdemolink (24 domains, 78 site checks, ~25 s cold, cached thereafter) the Sites view surfaced two WordPress installs that cannot reach their database (boostwith.ai, dev.boostwith.ai — the front page is a static index.html, so HTTP alone read fine), one with no tables (rainset.demolink.fi), a missing core `index.php` (chat.demolink.fi), a 403 front page (kotisivulinkki.fi), and a https↔http loop on a copy whose DNS points elsewhere (riverfinland.fi — visitors are fine).

Deferred to phase 4: global `/` search across actions and sites (there are no actions yet to search).

## Phase 4 — status (2026-09-24)

**Actions** (`internal/action`): ~45 actions wrapping the existing v-scripts, root-shell scripts and every `run.sh` menu function — the done-criterion "everything reachable from hs" is met. Per site (every domain): report, update preview/update, cache flush, permissions, revisions preview/clean, Redis, valolink-plugin, DB export, nginx purge, Let's Encrypt, wp-config editor, clone, staging, restore and restore rehearsal. Per tab: backup guard, hourly DB dry-run, restore, restic onboarding, DR-script check/generate; fail2ban, maldet, hardening, package updates, Hestia update; Redis, PHP-FPM, OpCache, MariaDB, memory audit; templates, cache headers; SMTP, mail queue; Netdata, deploy, WP-CLI; disk cleanup, service removal, apt repos, file-manager fix, safe reboot.

**Transparency over convenience, but no friction** (Reima, 2026-09-24: "I want to know what an action does and see in real time what's happening"):

- Nothing runs unseen: the plan screen shows the one-line note, the exact command, and **what the script says it does, read from its own source** (header comment, usage heredoc, or the setup/ menu's options) — it cannot drift from what runs.
- Friction scales with risk only: read-only → enter; changes → `y`; destructive → type the site or host name.
- Streamed actions show output live; interactive ones get the real terminal (`tea.ExecProcess`) — the old menus run unchanged.
- Afterwards the checks the action affects re-run, and the viewer appends each one's before → after state.
- Stopping a running action takes ctrl+c twice (SIGTERM to its process group).

**Action log** (`internal/actlog`, `/var/log/hs/`, root-only 700/600): `actions.jsonl` gets a start event (who — SUDO_USER or login@SSH client —, when, action, target, the exact command, mode) before anything runs and an end event with the exit code; `runs/<date>/<id>.log` holds the full transcript. Streamed output is teed; interactive sessions are recorded with `script(1)` (prompts included; input typed with echo off never reaches the file). A run with no end event shows as interrupted.

**Log tab** (`v`): hs actions (newest first, enter opens the transcript) ⇄ **Server logs** — every log present on the box: syslog, kernel, apt, unattended-upgrades, auth, fail2ban, maldet, Hestia's panel/error/backup/auth logs, nginx/apache, mail, MariaDB, Redis, PHP-FPM, journal units (streamer, cron, netdata, postfix), and per domain its nginx/apache access and error logs and WordPress debug logs. Reads are tail-bounded (last 5 000 lines, ≤ 32 MiB read from the end) — alavus had a 7.3 GB debug.log. `/` filters lines, `G` follows.

**Keys** — nvim-flavoured (Reima's request): ctrl+h / ctrl+l tabs, or 1–9 and 0 (Log) directly — letters switched tabs until 2026-09-25, when a stray `y` meant for a confirmation kept jumping to System; H / L panes inside a tab (Checks ⇄ Actions; on Log: hs actions ⇄ Server logs); j/k, gg, G (vim counts were dropped 2026-09-25 when digits became the tab keys); ctrl+d/u/f/b; ctrl+e/y scroll the detail pane and the plan box; l/enter in, h/esc back; [ ] previous/next site; / filter; `:` palette (fuzzy over every action, site, log and tab; `:q`). Multi-character key events (tmux, pastes, fast typing) are replayed key by key so gg and jjj survive.

Tested on hzdemolink (tmux-hosted session): site report streamed live with exit/duration; the Fail2ban menu handed the terminal and returned, re-checked, logged with its transcript; Server logs listed, fail2ban.log filtered to its bans. Fixed there: `script(1)` created transcripts world-readable (now pre-created 0600, appended), "3j" arriving as one event, setup/ plans unreadable (now summarised on screen, exact in the log). Found: `v-wp-info` prints blank fields and exits 0 when the site's database is unreachable.

Only read-only actions were run on hzdemolink; the write paths are covered by the same runner and by tests, not yet exercised on a box.

## Fixes — findings resolve where they are found (2026-09-24)

Reima's test for phase 4: "can I fix stuff easily from here — like moving the *.sql files out of every public_html?" Before this, 10 of 37 checks had no action, and most others pointed at a generic menu that threw away what the finding already knew.

`internal/fix`: a fix belongs to a check, plans from the **live box** at the moment it is opened (rescans; never trusts stored evidence), and produces a list of plain commands with a reason each. The TUI shows that list on the plan screen; `hs fix <id> [subject]` prints each command before running it; `--dry-run` prints the plan. One planner for preview and execution — what is approved is what runs. Logged like any action; affected checks re-run.

Reversible by default — files are moved, never deleted: dumps and debug logs to the site's own `private/hs-moved-<date>/` (outside the web root, inside the account and open_basedir, owned by the site user); suspicious PHP and stray core files to `/root/hs-quarantine/<date>/<domain>/<original path>` (root-only). `mv -n` never overwrites.

| Check | Fix |
|---|---|
| web.exposure (dumps) | move to private/ — per site, or every site at once |
| web.exposure (debug.log) | WP_DEBUG false, then move the log to private/ |
| site.debug | WP_DEBUG false |
| web.uploads-php | quarantine the files |
| site.core | quarantine added files, re-download the same core version (typed confirm) |
| redis.sites | WP_REDIS_DISABLE_GROUP_FLUSH + WP_REDIS_MAXTTL |
| web.template-usage (now one result per domain) | switch to wp-secure / wp-rocket |
| web.ssl | Let's Encrypt |
| hestia.services | clear that key |
| mail.delivery (postfix down) | start, flush, status |
| netdata (19999 open) | delete that firewall rule |
| systemd.failed | diagnosis: status + journal per unit |
| backups.nightly (restic unreachable) | diagnosis: TCP to the Storage Box port |
| site.http (no answer) | enter opens the site's error log |

Everyday site actions added: shell in the docroot as the site's user, PHP version picker (`hs site-php`), suspend / unsuspend, `v-dump-site` for local dev.

Checked on hzdemolink with dry runs (32-step move across 13 sites; core restore for chat.demolink.fi's missing index.php; firewall rule 11 = 19999 open to 0.0.0.0/0) and two real read-only diagnoses — which showed the Storage Box reachable again (the login ban has lifted) and hestia-web-terminal crash-looping since 2026-09-15. No change fix has been run on a box yet.

### Explained, keep-on debug logs, shells (2026-09-24, same day)

- Every fix carries **How it works** (what each command does, what changes on disk) and **To undo** (exact), shown on the plan screen above the computed steps. Reima: "I want to see what the fix does and how, so I won't be blindly doing stuff I don't remember well enough."
- **Debug kept on by choice.** Fix `debug-keep` (from the exposed-log finding and from `WP_DEBUG is on`): WP_DEBUG_LOG → `private/wp-debug.log` (never served, inside open_basedir), WP_DEBUG_DISPLAY false, old log archived, and `hs logcap add` — one logrotate block per log in `/etc/hs/logcap.conf` (size 50M, rotate 1, compress, copytruncate, `su` the site user), run hourly by `/etc/cron.d/hs-logcap` with its own state file; the system's daily logrotate is untouched. The plan shows the exact block. `site.debug` now reads that state as OK ("debug on by choice — log in private/, capped"), and warns separately when errors are displayed to visitors (WP_DEBUG_DISPLAY defaults to true) or the log sits in the web root or is uncapped. Detects debug-log-config-tool (alavus), which may override WP_DEBUG_LOG, and says so in the plan.
- **`!` opens a shell** without a confirmation box (self-evident, still logged with a transcript): on Sites or a site screen as the site's user in public_html with an `[hs] user@domain:path$` prompt (~/.bashrc still loads, `wp` works as-is); elsewhere root in /root. Also listed as actions. Checked on hzdemolink.

## Fleet sweep → hs gaps (2026-09-24)

A read-only pass over the live Hestia boxes (alavus, hzweb1, hzenergiatuote, kuumalahde, soutuveneet — installed v-server-audit plus hs's probes over stdin, nothing written) to see whether hs reports what is actually there and offers the fix where it reports it. Changes that came out of it:

- **Core checksum noise vs. backdoors.** Almost every box had PHP `error_log` files in wp-admin/, `.rnd`, `.htaccess`, and truncated php-ai-client files from interrupted updates; one blanket "core files added or modified" Fail buried the case that matters. `internal/wpfiles` classifies: modified files and unexpected PHP → Fail; missing → Warn (incomplete core); error logs in core dirs → Warn (downloadable); leftovers → Warn. New fix `wp-core-noise` quarantines logs and leftovers without a core download.
- **Known plugin PHP in uploads** (WPML twig cache — 162 files on ykiveneet.fi; Sucuri; WP All Import) reads as Configured and is skipped by the quarantine fix.
- **Dump patterns** extended (ykiveneet's `wp-config-backup.php`, `.orig`, `.txt`, `*.sql.zip/.bz2/.xz`); shared by check and fix.
- **Proxy templates judged by content** (the security-rules marker), not by name — soutuveneet's hand-rolled `wprocket` has none.
- **postfix stopped** shows since when: hzweb1 since 2026-08-21, kuumalahde since 2026-08-29 (hzdemolink 45 days) — WordPress mail was not leaving those boxes.
- **maldet** evidence names the missing dependency (`ed`, `inotify-tools` — four boxes); fix `maldet-deps`.
- **Firewall** fix `firewall-restore` (soutuveneet: no iptables, 432 failed bans), offered from both the firewall and fail2ban findings.
- **Redis keyspace** fix `redis-guard-all` (three boxes at 1–3 % TTL): constants per object-cache site plus one `wp cache flush`.
- **unattended-upgrades never ran** is now a Warn (soutuveneet: 49 security updates waiting); fix `apt-timers`.

Found but not hs's to fix: ucweb1's SSH host key changed; ucdemolink and five DigitalOcean aliases time out (retired?); no box carries the alavus backdoor indicators.

## Fleet sweep → false positives and fix-plan bugs (2026-09-30)

`hs check --json --sites` on all nine boxes (502 non-OK), then the safe fixes applied. What hs got wrong, and the change:

- **`persist.outbound`** listed nginx → Apache on the box's own public IP (:8443/:8080) on every box — 30 findings. A connection whose remote address equals its local address and whose remote port is a local listener is the box to itself and is skipped.
- **`pkg.integrity`** flagged `/usr/bin/restic` on every box: `restic self-update` (0.19.1 over Debian's 0.14.0). Accepted only while the binary reports a newer version than the package; an equal or older binary that differs still warns.
- **`persist.units`**: DigitalOcean's `vpc-peering.service` (cloud-init) is known.
- **Uploads PHP**: MailPoet's Twig cache, Really Simple SSL's `code-execution.php` probe, MC4WP's exit-guarded debug log and WP All Export's (empty) `functions.php` are known. Entries without a trailing `/` now match one exact file, not a prefix.
- **`site.http`**: a 401 from a domain with an HTTP password (`/root/.hestia-staging-auth/<domain>` or Hestia's `nginx.conf_htaccess`) is OK — five hzweb1 staging copies read as "refuses its home page".
- **`firewall-restore`** restarted `hestia-iptables`, which only restores `/etc/iptables.rules` — empty on soutuveneet, so nothing loaded. The plan now runs `v-update-firewall` (rebuild, apply, save) first, and `hs f2b repair` before restarting fail2ban, which would not start on an exim jail with no log. The not-running fail2ban finding suggests the same pair instead of `systemctl start` (delicatessen, viona and soutuveneet all failed that way after a reboot).
- **`debug-keep`** moved the log and then repointed `WP_DEBUG_LOG`; a request in between wrote a fresh public `wp-content/debug.log` (soutuveneet.fi). Repoint first, then move.
- **`hs f2b reload|restart`** killed a healthy reload after 3 s (web1: eight jails, a long recidive list) and asked for status before the socket was up. 20 s bound, then up to 15 s of status polling.

## Package repositories that stop delivering (2026-09-30)

viona ran Hestia 1.10.2 for six weeks after 1.10.5 shipped: `/usr/share/keyrings/hestia-keyring.gpg` had been an empty file since install (the installer's hkp keyserver fetch fails silently), and the sury keyring held B188E2B695BD4743 with its old expiry (2026-02-04) while the vendor had since extended it to 2028. apt kept using stale lists, Apache was one `apt-get upgrade` away from switching to Debian's build, and `apt-daily.service` reported success every day — neither the journal nor `/var/lib/apt/periodic` stamps show a failing repository.

`internal/aptrepo` checks every enabled `deb` source (one-line `.list` and deb822 `.sources`, inline `Signed-By` keys included) the way apt would, without `apt-get update`:

1. **Offline:** a `signed-by` keyring that is missing or empty → failing ("delivers no updates"); every primary key past its expiry (`gpg --show-keys`, private GNUPGHOME) → failing with the date.
2. **Network:** GET `URI/dists/SUITE/InRelease` (flat repos `URI/DIR/InRelease`), store it under `/var/lib/hs/apt-probe/` (never `/var/lib/apt`), `gpgv --status-fd 1` against the keyring (armoured `.asc` dearmored into the probe dir) — GOODSIG+VALIDSIG passes; EXPKEYSIG, NO_PUBKEY, BADSIG, ERRSIG, unreachable, non-200 fail with the reason; `Valid-Until` in the past = stale mirror.

Surfaces: the check **`updates.repos`** (security, MinInterval 6 h, one Fail per failing repository with the fix), **`hs apt status [--json]`** (one JSON line: `repos{total,ok,failing[{url,suite,host,reason,fix}]}`, `securityPending`, `unattended{configured,scope,lastRun}`), and the **`updates`** field of `v-server-health` / `hs compat health`, which EngineLink stores and notifies on (`server_updates_failing`, once per episode, re-armed when every repository verifies again). `hs apt repos` stays the interactive view — it runs `apt-get update` and prints apt's own words.

## robots.txt (2026-09-30)

soutuveneet.fi: PerplexityBot walked every category × `?product_orderby=` / `product_order=` / `product_view=` / `product_count=` permutation. Every query string bypasses the wp-rocket page cache, so each was a full PHP render — load 15 on two cores. The robots.txt it read was Hestia's placeholder (`# hestiacp autogenerated robots.txt`, `User-agent: *`, `Crawl-delay: 10`, written into every new web domain from `install/common/templates/web/skel/public_html/`), which also shadows WordPress's virtual robots.txt, so there was no Sitemap line. On hzdemolink every WordPress site still had it.

**`site.robots`** (per WordPress site; WP-CLI with plugins and themes skipped, sitemap probed locally with `HTTPLocal`, MinInterval 6 h) reads the physical file and the site (`internal/robots`):

| File | Reads as |
|---|---|
| none (WordPress's virtual robots.txt) | OK; a WooCommerce shop without the rules → Warn. If Rank Math / SEOPress / AIOSEO serve robots rules (virtual only — a physical file silently overrides them) the fix is their editor, with the lines to paste in the finding; hs writes nothing |
| Hestia's placeholder | Warn: shadows WordPress's robots.txt, no Sitemap, no wp-admin rule (+ the SEO plugin's rules, when one serves them → `robots-unshadow` moves the placeholder to private/) |
| custom file | Warn when there is no Sitemap line, or a shop has no sort/filter rules |
| with the hs block | OK when the block is what hs would write now, else Warn (sitemap or shop pages changed) |

**`hs fix robots DOMAIN`** → `hs robots write DOMAIN --sum S`: everything outside `# hs:robots begin` / `# hs:robots end` stays (Hestia's placeholder comment is dropped, its User-agent/Crawl-delay kept); the block adds whatever the rest of the file lacks — `Disallow: /wp-admin/` + `Allow: /wp-admin/admin-ajax.php`, the first sitemap that answers 200 (the SEO plugin's index, else `wp-sitemap.xml`, on the WordPress home URL's host), and for WooCommerce `Disallow` for `orderby`, `product_orderby`, `product_order`, `product_view`, `product_count`, `add-to-cart`, `filter_`, `min_price`, `max_price` query strings plus the cart/checkout/my-account pages at the permalinks of `woocommerce_*_page_id` (localised — `/ostoskori/`, never a hardcoded `/cart/`; a page on the front page is never disallowed). The plan shows the whole resulting file and its sum; the write re-reads the site and refuses anything else, refuses when an SEO plugin should own robots.txt, and does every docroot read and write as the site's user (644, owned by it) so a symlink in robots.txt's place cannot become a root write. Previous file: `private/hs-backup-<date>/robots.txt.<time>` and `/var/lib/hs/backups`. `hs robots show DOMAIN` prints the result and writes nothing.

**robots.txt is advisory.** Well-behaved crawlers obey it; the rest need enforcement in nginx through a per-domain `nginx.ssl.conf_<name>` (and `nginx.conf_<name>`). Hestia's default templates and our wp-rocket ones include `%home%/%user%/conf/web/%domain%/nginx.ssl.conf_*` at server level (default.stpl, wp-rocket.stpl line 164), so such a file needs no template change and survives rebuilds. What soutuveneet got, and what hs should make of it: next section.

## Crawlers that ignore robots.txt (2026-10-01)

The day after the robots block, Meta's AI crawler did the same walk on soutuveneet.fi, 12:00–14:31 UTC: ~20 000 requests at ~2.4/s (Crawl-delay 10 ignored). 57.141.0.0–57.149.255.255 is RIPE `FB-BLOCK`, so the crawler is genuinely Meta's. It fetched 7 872 Disallowed sort/count/view URLs ~20 h after Meta had fetched the new robots.txt. (That fetch came from Meta's `facebookexternalhit`; `meta-externalagent` itself never requested robots.txt in the logs since 2026-09-05.) The crawler drives a headless browser, so each page view also POSTs Complianz's `/wp-json/complianz/v1/track` and `?wc-ajax=get_refreshed_fragments`. Measured cost: 0.02 s for a cached listing; ~0.86 CPU-s for the same listing with a query string, 0.47 s for the cart refresh and 0.57 s for the consent tracker. That is ~1.7 CPU-s per rendered view, on 2 vCPUs.

Reima's constraints: the customer is on a budget (no upsizing), and crawlers must not be blocked outright, only slowed, with the trap closed. The PerplexityBot 429 block from 2026-09-30 was removed in favour of the following.

**Live on soutuveneet** (soutuveneet.fi + ykiveneet.fi; moottoriveneet.fi is an `.htaccess` redirect and never reaches PHP; backups `/root/hs-moved/20261001-crawlers/`):

- `templates/nginx/valolink-crawlers.conf` → `/etc/nginx/conf.d/` (http level, maps and zones only). The crawler family is the UA token ending in bot/agent/crawler/spider/externalhit/catalog followed by `/`. The `/` keeps phones like `CUBOT X30` out, and in-app browsers (`FBAN/…`) have no such token.
- `templates/nginx/crawlers-domain.conf` → `nginx.ssl.conf_crawlers` per opted-in domain:
  - Crawler + sort/count/view/per_page/add-to-cart argument → 301 to the plain path, served from cache.
  - Crawler + Complianz REST or cart refresh → 204.
  - Uncached requests (any query string or non-GET, static files excluded) are limited to 30/min per crawler family (burst 20) and 2/s per IP (burst 40), with 429 above that. The family is the unit because Meta crawls from dozens of IPs. Logged-in users and the box's own address are exempt from the per-IP limit.
  - `return` runs in the rewrite phase, before `limit_req`, so 301s and 204s never count against a limit.
- `templates/fail2ban/vl-hammer-jail.conf`: stock `nginx-limit-req` filter on zone `vl_ip` only. 20 rejections in 60 s → 1 h ban, and recidive escalates. Crawler IPs are never jailed: banning Meta's addresses one by one would amount to blocking it.
- Sort links get `rel="nofollow"` in the theme:
  - Avada (soutuveneet.fi): child-theme copy of `templates/wc-catalog-ordering.php`. Avada loads it with `get_template_part`.
  - Zuka (ykiveneet.fi): the child theme is installed but **not active**, so overrides there never load. Instead the mu-plugin `valolink-sort-nofollow.php` points `wc_get_template` at patched copies of `loop/toolbar.php` and `loop/orderby.php`.
  - Both are copies of the parent and need a diff after theme updates.
- FPM: `soutuveneet.tpl` (both pools; a box-specific copy of Hestia's default) went from `max_children 20`/spare 5–10 to 8/2–4. Measured PSS: 69 MB (soutuveneet.fi) and 50 MB (ykiveneet.fi) per worker. On 2 vCPUs, more workers than that only queue in memory instead of in nginx.

Gotchas from the rollout:
- WP Rocket's cache purge is not visible for up to `open_file_cache_valid` (60 s), because nginx keeps serving the deleted `index-https.html` from its descriptor cache.
- `memory.fpm-ceiling` should already have flagged 2 × 20 workers on a 3.9 GB box; check why the 2026-09-30 sweep did not.

**hs backlog**
- [ ] `nginx.crawlers` (box) + `site.crawlers` (per WooCommerce site) checks, and a `crawler-guard` op:
  - Install `valolink-crawlers.conf` (ordering like `valolink-cache-headers.conf`) and the per-domain include.
  - `nginx -t` before reload; restore on failure.
  - Plan shows the domain list. Warn on a shop whose access log shows crawlers on permutation URLs and has no include.
- [ ] The jail as part of `setup/fail2ban.sh` / `internal/f2b`, reloaded when a domain opts in.
- [ ] One list of WooCommerce permutation arguments shared by `site.robots` and the nginx trap map. robots lacks Zuka's `per_page`; the trap map lacks `filter_`/`min_price`/`max_price` (WooCommerce layered nav; it should 301 them too).
- [ ] `site.sort-links`: fetch one shop listing (cache-busting argument) and count sort/count links without `rel="nofollow"`. The fix depends on the active theme: a child template where `get_template_part` loads it and the child is active; otherwise the `wc_get_template` mu-plugin. hs should name which applies and diff the copy against the parent after theme updates.
- [ ] `memory.fpm-ceiling`: also weigh vCPUs. On soutuveneet ~0.9 CPU-s per uncached request means more than ~4 × vCPU workers only adds queueing. Count box-specific copies of Hestia's default (`soutuveneet.tpl`) as hs-unmanaged in the per-template list.

## Staging copies without live's uploads (2026-09-30)

`v-wp-staging-create` bind-mounts live's `wp-content/uploads` read-only into the staging copy and, since 2026-09-25, persists it with a tagged `bind,ro,nofail` line in `/etc/fstab`. Copies made before that lost the mount at the next reboot — soutuveneet, and delicatessen (rebooted 12:54 on 2026-09-30): staging's uploads was its own 28 KB writable folder, pages without images, update-run reviews of a site that was not live's.

`internal/copies` lists a box's copies the way `v-wp-copies` does (copy registry `/root/.hestia-site-copies/*.conf`, then the older URL store `/root/.hestia-staging-urls/<src-user>_<src-domain>` — split at the last `_`, users may contain one — then wp-configs setting `WP_ENVIRONMENT_TYPE` staging/development, source unknown). **`site.staging-uploads`** runs for every staging copy (clones keep their own uploads): Fail when staging's uploads is not a mount point (from `/proc/self/mountinfo`) or is mounted writable; Warn when it is mounted from another directory, or read-only but without the tagged fstab line (the next reboot breaks it); OK when mounted read-only from live's uploads and persisted. A copy with no known live site reads Warn/Configured and points at `v-wp-copies --mark`.

**`hs fix staging-uploads DOMAIN`** runs exactly the script's two functions: `mount --bind`, `mount -o remount,ro,bind`, a root write probe that unmounts again if the mount is writable (bind_mount_uploads_ro); then the fstab backup under `/var/lib/hs/backups`, the tagged line (an earlier one for the mount point replaced), `systemctl daemon-reload`, `findmnt --verify` (persist_uploads_mount). Steps already true are left out. Every directory on both paths is refused if it is a symlink, at plan time and again right before mounting — root must not mount over a place a site user points it at. Staging's own files stay underneath the mount, hidden, not deleted.

## Mail through Resend: senders and pacing (2026-09-30)

Every box relays through smtp.resend.com, and on 2026-09-30 about a third of relayed mail bounced (hzweb1 134 bounced / 86 sent in three days). Three causes, read from the logs, not guessed (a first guess — the RFC 822 `root (Cron Daemon)` From form — was tested on hzdemolink and Resend accepted it):

- **Unverified sender domain.** Hestia's PHP pools send with `-f admin@<domain>`, and WordPress's own From is `wordpress@<domain>`; the Resend key only has `demolink.fi` verified (not its subdomains, not valolink.fi) → `550 This API key is not authorized to send emails from <domain>`. `/etc/postfix/generic` only covered root@, www-data@ and the hostname.
- **Rate limit.** Resend answers bursts (backup time, alert storms) with a *permanent* `550 Too many requests`, so postfix dropped the mail.
- **Bounce notices** for the two above go out with the null sender and fail as `550 Invalid from` — noise that disappears with the causes.

`hs op smtp-resend-guard` (and `smtp-relay` when a sender is given): `hs_sender_canonical` rewrites envelope senders off the verified domain to the box address (`sender_canonical_classes = envelope_sender` only), `hs_smtp_header_checks` rewrites only the From header and keeps its display name (Reply-To untouched — `header_sender` would also rewrite Reply-To, so it is not used), `hs_smtp_reply_filter` turns the rate-limit 550 into a 450, and `smtp_destination_rate_delay = 1s`. Check `mail.resend-guard`. Customer-facing mail on the fleet goes through SMTP plugins (WP Mail SMTP, Easy WP SMTP), not postfix — no customer recipient appeared in three days of logs.

## Redis object cache — the documented layout (2026-09-25)

Read from the redis-cache plugin's README, FAQ and CHANGELOG and its 2.8.0 drop-in source, then checked on the live boxes. `internal/redisinfo` holds the model; checks and fixes share it.

- Documented layout per site: its own `WP_REDIS_DATABASE` and `WP_REDIS_PREFIX` (FAQ — sharing is how a site ends up redirected to another's domain), `WP_REDIS_MAXTTL`, no `WP_REDIS_SELECTIVE_FLUSH` (README: unsupported, "terribly slow Lua script").
- `flush()` = FLUSHDB of the site's database (or the selective Lua scan); `flush_group()` = Lua scan of the whole database unless `WP_REDIS_DISABLE_GROUP_FLUSH` redirects it to `flush()`. So DISABLE_GROUP_FLUSH is safe only with a database of its own. Earlier hs advice and v-wp-redis-install set it unconditionally (and SELECTIVE_FLUSH with every own database — where kuumalahde's 393k Lua scans came from); both corrected.
- Fleet: hzweb1 had five object-cache sites in database 0 (one without a prefix); alavus/hzenergiatuote/soutuveneet one site each in db0 without MAXTTL; staging copies with SELECTIVE_FLUSH; kuumalahde prod already bounded; every box `lazyfree-lazy-user-flush no`; all drop-ins 2.8.0 (3.0.0 fixes stuck pipelines).
- `redis.sites` is now one finding per site listing every deviation (shared database — Fail when the prefix is shared too —, missing prefix, no MAXTTL, selective flush, group flush off on a shared database, drop-in behind the plugin) plus "more sites than databases". `redis` carries hit rate, FLUSHDB and Lua scans per hour, evictions, and warns on blocking flushes when a database exceeds 50k keys.
- Fixes: `redis-own-db` (free database by the same rule as v-wp-redis-install, prefix/MAXTTL on the way, old keys removed from the shared database by prefix with SCAN + UNLINK — never FLUSHDB of a shared database), `redis-maxttl` / `redis-maxttl-all` (background FLUSHDB only on an own database), `redis-no-selective`, `redis-dropin` (`wp redis update-dropin`), `redis-group-flush` (own-database sites only, offered when Lua scans are costly), `redis-lazyfree` (CONFIG SET + redis.conf), `redis-databases`.
- `v-server-audit` no longer advises the guard constant; it reports sites without MAXTTL and sites sharing a database.

## run.sh's menus → operations (2026-09-25)

Reima: "id like to migrate all of the interactive stuff from the old hestiascripts to the tui". hs no longer runs anything in `setup/` — every menu item is an **operation** (`internal/op`): a form (each field with today's value beside it and a suggestion pre-filled), a plan computed from the live box with the same planner for preview and run, How / Undo text, and `hs op ID [--site D] key=value … [--dry-run]` for the CLI. Enter on a finding opens the operation that resolves it (`Resolves` / `Applies`). The source was a full inventory of every prompt in run.sh, setup/ and the prompting scripts.

| run.sh | now |
|---|---|
| 2 WP-CLI | `wpcli` (install or `wp cli update`, wp-rocket-cli only if missing), `php-cli-functions` (Hestia's own CLI `disable_functions`, CLI php.ini only) |
| 3 Redis | `redis-install` (cap, policy, lazyfree, PHP extension), `redis-memory` (live `CONFIG SET` + redis.conf — **no restart**; run.sh's restart emptied every cache), `redis-php-ext` |
| 4 Fail2ban | `f2b-wp-jail`, `f2b-restart`, `f2b-jail-limits`; the repair logic is `hs f2b repair` (self-ban guard, ban mails off, xmlrpc filter line, jails without logs disabled — each change printed) and `hs f2b reload|restart` (killed after 3 s if stuck) |
| 5 Maldet | `maldet-install` (+ ed, inotify-tools), `maldet-alerts` (detect-only kept as policy), `maldet-scan` — run.sh's scan passed a shell glob and maldet reads only `$1`, so it scanned the first site only (verified in maldet's source); now `maldet -a /home/?/web/?/public_html` |
| 6 Netdata | `netdata-install`, `netdata-tune` (profile now `templates/netdata/netdata.conf`). "Open port 19999" dropped — the streamer proxies Netdata; the netdata fix closes such a rule |
| 7 Security | `unattended` (scope field; `20auto-upgrades` from `templates/apt/` instead of the `dpkg-reconfigure` dialog; since 2026-10-21 a `php` field adds Sury's origin and the run moves to 01:00 UTC — see *2026-10-21*), `swap` (create; since 2026-09-30 also resize — see *Memory*), `ssh-keys-only` |
| 8 SMTP | `smtp-install` (refused where exim4 is installed — apt would remove Hestia's mail server), `smtp-relay` (API key a masked **secret**), `smtp-recipients` (no longer switches fail2ban to a mail per ban), `smtp-test` |
| 9 PHP-FPM | `fpm-profile` (per version or all, per profile or all), `php-add-version` (Hestia's own `v-add-web-php` + redis extension, instead of run.sh's own sury repo steps) |
| 10 OpCache | `opcache` (version or all; never lowers `max_accelerated_files`; graceful FPM reload); since 2026-11-20 `php-memory` raises `memory_limit` in the FPM php.ini to 256M where lower (check `php.memory-limit`). A default in php.ini, not `php_admin_value` in the profiles, so it reaches pools on Hestia's own templates too and a site can still raise it. Reason: UpdraftPlus had been lifting every request to 256M, and removing it left logscale.fi answering 500 on the 128M default |
| 11 MariaDB | `mariadb-buffer` (`SET GLOBAL` online resize + my.cnf — **no restart**; refuses > 75 % of RAM) |
| 12 Templates | `web-templates` (cache-headers drop-in, then `hs templates install`), `web-rebuild` (rebuild domains on wp-* templates, `nginx -t` before reload) |
| 13 Maintenance | `updates-preview` / `updates-apply` / `apt-changelog` (Go port of the apt classifier, `internal/aptinfo`), `apt-repos` (`hs apt repos`), `remove-service` (typed confirm; only clears a hestia.conf key that names that service), `filemanager-fix` (the SessionStorage.php shipped with the installed Hestia, not GitHub main) |
| 14 Disk | `disk-apt`, `disk-journal`, `disk-wp-caches`, `disk-transients`, `disk-php-sessions`, `disk-wpcli-cache`, `log-trim` (truncate / keep 500 / cap with logcap — always in place), `logs-rotated`, `ncdu` (interactive op) |
| 15 Audit | unchanged actions (`v-server-audit`, `v-server-memory`) |
| v-wp-config | `wp-config` site form: the 17 defines, only changed ones written, `--raw` where PHP literals |
| v-wp-clone-site, v-wp-staging-create, v-wp-migrate-site | `clone`, `staging`, `staging-teardown`, `migrate-finish` — forms over the scripts' flags; an overwrite switch makes the confirmation typed (`RiskOf`); teardown refuses a site that is not staging |
| setup-restic-backup.sh | `restic-setup` (password a secret → `SB_PASS`; interactive because key mode may prompt remotely) |

**Stays TTY-only, by design:** `v-restore-restic` (guided restore, its own typed confirmation), `make-restore-script.sh` (the output is a root credential — written to a file, never shown), `safe-reboot.sh` (the typed hostname is the last bail-out before its commit point; replacing it with the TUI's confirmation was declined).

**Building blocks added:** `hs conf set|unset|install|get` (config edits keeping each line's form, missing keys after their commented example or `--after` a key, before → after printed, previous file under `/var/lib/hs/backups/<path>.<time>` — never next to the original, where jail.d or cron.d would read it; backups within one second never overwrite each other); `hs apt preview|repos`; `hs f2b`; `hs templates install`; secret fields (masked, passed as `HS_SECRET_<KEY>` in the environment, never in argv, the action log or the plan; `hs op` refuses one given as an argument); interactive operations (ncdu, restic onboarding) get the terminal; `RiskOf` for value-dependent confirmation.

**Found while porting:**
- Apache `wp-secure` was never usable on a php-fpm box: run.sh wrote it to `templates/web/apache2/`, but Hestia reads `apache2/$WEB_BACKEND/` (`is_web_template_valid`), and the HTTPS template's `<Directory %sdocroot%>` never matched the injection, so `wp-secure.stpl` had no rules. `hs templates install` writes both into `apache2/php-fpm/` (verified on hzdemolink). **These Apache rules have never served real traffic — test on staging before assigning.** The nginx templates came out byte-identical to the shell version.
- hzdemolink's WordPress jail had no `ignoreip` (the 2026-07-05 self-ban guard); fixed there by `hs f2b repair`, and now a finding (`fail2ban`: "WordPress jail can ban this box's own addresses").
- `smtp-recipients` in run.sh set `action = %(action_mwl)s` — the per-ban mail its own fail2ban repair turns off.
- SSH: run.sh edited `sshd_config`, which a cloud image's `sshd_config.d/*PasswordAuthentication yes` silently overrides. `ssh-keys-only` writes `sshd_config.d/00-hs-keys-only.conf` (read first), refuses without an authorized key and a key login in the journal (30 days) or when this session came in by password, and runs `sshd -t` before reloading.

Tested on hzdemolink: dry runs of every operation against the live box; real runs of `fpm-profile` (standard, 8.3), `hs f2b repair` + reload, and `web-templates`. The other change operations are covered by tests and dry runs only. `run.sh` and `setup/` stay in the repo for boxes without hs until phase 5.

## Security hardening (2026-09-25)

Built from docs/security-hardening.md after the May 2026 compromise — that document is the record
(each control, its check, its operation, what is open). What it added to hs: checks for the web
terminal, Hestia advisories (live from GitHub), API, panel 2FA, IPv6 exposure, SSH/panel exposure,
egress, private and authorized keys, persistence (indicators, processes, outbound, accounts, cron,
unpackaged binaries and units, webshells, root-owned PHP, dpkg --verify), log retention, auditd,
/tmp noexec, PHP shell functions, phpMyAdmin exposure, signed updates; `hs watch` (new-since-accepted
findings, mailed once a day, JSON line, `v-server-ioc-watch`); `hs firewall` (IPv6 mirror of Hestia's
public rules, outbound log/drop, C2 block list; custom.sh hook + boot unit); `hs conf block`; the
indicator list `internal/ioc/indicators.txt`; operations for all of it. The streamer fails closed
(both implementations), and `v-hestiascripts-update` installs only commits signed by a key in
`/etc/hs/allowed_signers`.

## Memory: swap, kernel knobs, the FPM ceiling, alarms on pressure (2026-09-30)

EngineLink raised a Netdata alarm on kuumalahde (UpCloud, 7.9 GB, 1 GB `/swapfile`): swap 94 %
used. A read-only look: `vmstat` si/so 0, 3.2 GB MemAvailable, no OOM kills — pages parked during
an old peak, harmless. Netdata's stock `used_swap` fires on swap *fill level*, which says nothing
about pressure. The risk that look did find was the ceiling: the kuumalahde.fi pool allowed
`pm.max_children = 50` with ~250 MB workers on a 7.9 GB box (MariaDB 1.4 GB, Redis 633 MB of a
1.12 GB cap) — a traffic spike would OOM it. Reima: "add something I can adjust swap size and
swappiness and other settings to the hs tui, and I'd like alerts when resources on a box are
actually getting thin." What that became:

- **`memory.swap`** no longer calls a well-used swap "real memory pressure". It reads
  `/proc/pressure/memory` (PSI): full but nothing stalling → OK "parked, no memory pressure";
  ≥ 90 % full *and* tasks stalled ≥ 20 % of the last minute → Warn. Evidence carries the
  areas, `vm.swappiness` and MemAvailable.
- **`memory.fpm-ceiling`** keeps the PSS-based projection (`sum(pm.max_children)` × private +
  shared vs RAM, from `box.FPMWorkerMemory`) and now lists the ceiling per backend template
  (`box.FPMTemplates`: domains × max_children) so the operator sees which template to lower.
  A second result, subject `now`, appears when PSI shows stalls: some ≥ 20 % → Warn, full ≥ 5 %
  → Fail — the box thrashing, not merely projected to.
- **`swap`** (op) creates *or resizes* `/swapfile`. Resize: the new file is made and switched on
  as `/swapfile.new` first (a full disk fails before anything changes; pages leaving the old file
  have somewhere to go), `swapoff /swapfile` — refused at planning time unless MemAvailable covers
  what is in swap with 512 MB to spare —, the old file moved to `/root/hs-moved/<date>/swapfile`
  (never deleted; stale pages, rm once satisfied), then the new file off for a moment, renamed to
  `/swapfile` (an active swap file cannot be renamed — `vfs_rename` refuses `S_SWAPFILE`) and on
  again; the fstab line does not change. Swap on a partition or another path is refused, not
  automated.
- **`vm-sysctl`** (op): `vm.swappiness` (10 suggested when at Debian's 60 — the kernel parks idle
  PHP/MariaDB/Redis heap early even with RAM to spare, which is how a 1 GB file reads 94 % with
  nothing moving; not 0, that is no swapping until the box is out), `vm.vfs_cache_pressure` (50 —
  WordPress stats thousands of files per request), `vm.overcommit_memory` (1 when Redis is
  installed — its RDB save forks and its startup log asks for it). Written with `hs conf set` to
  `/etc/sysctl.d/90-hs-memory.conf`, applied with `sysctl -p` on that file; the plan names any
  other sysctl file setting the same key. Enter on a "parked" swap finding opens this; other swap
  findings open `swap`.
- **`fpm-pool-size`** (op): lowers a pool template's `pm.max_children` (and pm mode / spare
  workers) *in the template* — Hestia re-renders every pool file from its template on
  `v-rebuild-web-domain` / `v-change-web-domain-backend-tpl`, so a pool file edited directly is
  lost at the next rebuild. Then `v-rebuild-web-domain USER DOMAIN no` per domain on it,
  `php-fpmX.Y -t`, a graceful `try-reload-or-restart`, and the rebuilt pools' pm lines. The form
  pre-fills a size that fits when the box is over budget: RAM − 1 GB system − MariaDB buffer pool
  − Redis cap, ÷ one worker's private memory (PSS), shared across pools by their share of today's
  ceiling. Hestia's own templates (`default`, `PHP-X_Y`) get a note that an upgrade may rewrite
  them; `fpm-profile` makes ours.
- **Netdata alarms on pressure** — `templates/netdata/health.d/`, installed by **`netdata-alarms`**
  (and by `netdata-install`) to `/etc/netdata/health.d/`, reloaded with `netdatacli reload-health`
  (no restart, no metrics gap; restart where netdatacli is missing). Names are what EngineLink's
  alarm list shows (`poll-server-alarms` reads raised alarms through the streamer's
  `/netdata/alarms`):

  | alarm | on | warn | crit | why |
  |---|---|---|---|---|
  | `hs_ram_pressure` | `system.memory_some_pressure`, `${some 60}` | > 20 % (clears < 10) | > 50 % (clears < 30) | some task stalled on memory that share of the last minute; 0.00 on a healthy box |
  | `hs_ram_stall` | `system.memory_full_pressure`, `${full 60}` | > 5 % (< 2) | > 20 % (< 10) | every task stalled — thrashing; the OOM killer is next |
  | `hs_swap_io` | `mem.swapio`, `average -3m absolute` | > 1024 KiB/s (< 512) | > 8192 (< 4096) | swap that *moves*; parked swap moves nothing |
  | `hs_cpu_pressure` | `system.cpu_some_pressure`, `${some 300}` | > 30 % (< 20) | > 70 % (< 50) | runnable tasks waited for a CPU over five minutes — capacity, not a spike |

  `swap.conf` carries the stock file's name on purpose: a file in the operator's `health.d` takes
  the stock file's place (Netdata's documented override rule), which retires `used_swap` and the
  silent `30min_ram_swapped_out`. Stock `ram_available` (MemAvailable < 10 %) and `oom_kill` are
  left alone — they measure the right thing and are raised in the API whatever their `to:` line.
  Syntax checked against Netdata's stock `health.d/swap.conf`, `ram.conf`, `cpu.conf` and
  `REFERENCE.md` (master, 2026-09-30) and the PSI collector source: the dimension ids are
  `some 10` / `some 60` / `some 300` and `full …` — with a space, hence `${some 60}`; the kernel's
  own moving averages, so no lookup window. The `system.*_pressure` charts exist only with PSI
  (Debian 12 has it); without them Netdata creates no alarm and the check caps at Configured.
- **`netdata.alarms`** (check): the two files identical to the repo → then `/api/v1/alarms?all`
  must list the `hs_` alarms and not `used_swap`; OK only then (files on disk alone are
  Configured/Warn). `netdata` itself is unchanged.

Not exercised on a box: hzdemolink has not run the new operations (the resize's two swapoffs and
the health files' loading are the two things to watch there first: `hs op swap --dry-run`, then
`hs op netdata-alarms` and `hs check --section monitoring`).

## 2026-10-09: firewall truth, restic-only health, scanner jail

- **`firewall` counted lines.** kuumalahde showed "45 rules loaded" while INPUT was ACCEPT: `v-update-firewall` had saved an empty `/etc/iptables.rules` on 2026-08-27 (iptables was installed a day later) and the 2026-09-25 reboot restored it. The Apache backend (staging without nginx's basic auth), Netdata and the streamer were public for two weeks. The check now fails on an INPUT policy that is not DROP (or a final unconditional DROP), on a saved file without `:INPUT DROP` when `hestia-iptables` restores it at boot, and — the lockout guard — on a rules.conf with no ACCEPT for sshd's port, because every fix it suggests is `v-update-firewall`, which ends with policy DROP.
- **`v-server-health` is now `exec hs compat health`.** The bash script's `${REPO}${user}` join (above) meant EngineLink never saw a restic age: it reported tarballs, and nothing at all for kuumalahde. `compat health` counts restic only: every user is listed, `ageHours` is null with an `error` when there is no readable snapshot, `hourlyAgeHours` comes along, `source` is always `restic`. The apt probe runs beside the restic probes so the report stays inside EngineLink's 30 s.
- **`hs op f2b-scanner-jail`** (`vl-scanner`): 40 non-asset 403/404/444 answers in 5 min from one address → http/https banned for 1 h, doubling up to a week. Web ports only, and its `[recidive]` stanza keeps scanner bans out of recidive's all-port ban, so a false positive never closes SSH. Tuned against two days of logs on six boxes. `hs f2b repair` adds the self-ban guard to it; `fail2ban` warns "no scanner jail".

## Open questions

- **Security-sensitive actions in `hs serve`**: the streamer allowlist today is name-based (`v-*`). Under one binary, keep the rule that root-shell-only operations (restore, reboot, DR script) are **not** reachable over HTTP — enforce it with an explicit per-action `Remote: false` flag, checked in `serve`, rather than the name prefix.
- **Per-site integrity checks** call `wp core verify-checksums`, which fetches checksums from api.wordpress.org — cache per WP version to keep the hourly run cheap.
- **Exemptions**: some sites legitimately fail a check (no Redis on a tiny site). Exemptions live in `/etc/hs/exemptions.yaml` with a reason and date, and render as NA with the reason — never silently green.

## 2026-10-13: scanner jail spares a page's own broken requests

After the 2026-10-08 updates WooCommerce's checkout on energiatuote.fi asked for `/kassa/undefinedwc/store/v1/cart` (its Store API root missing, resolved relative to the page) about 40 times in minutes, and `vl-scanner` banned 20 shoppers — mostly DNA/Telia mobile CGNAT addresses — mid-checkout. The filter now ignores a request whose https Referer is a non-root, slash-ended page path that the request strictly extends. Replayed on all nine boxes' logs: only those shoppers stopped being banned; a plain "any https Referer" exemption would have freed 123 scanners on hzweb1 alone (they send the probed URL as Referer).

## 2026-10-19: Netdata's go.d loop, and mail only for criticals

- **The loop.** viona (1 vCPU, 2 GB) went into memory pressure on 2026-10-18 at 07:37 UTC, three seconds after its daily nightly update (2.12.0-229) restarted Netdata: 20 critical and 79 warning mails in a day, the connection tracker at 54 k of 65 k (all TIME_WAIT between the box's own addresses), Apache's `error.log` at 4.3 GB. go.d's service discovery had found Apache, nginx and PHP-FPM on every address and started collectors against `/server-status`, `/basic_status`, `/nginx_status` and `/status`. Hestia serves none of them (403 and 404), and this nightly retried each failed job with no pause: 332 requests a second. Disabling the apache and lighttpd modules only moved the loop to the next ones, so **`templates/netdata/go.d.conf` sets `default_run: no`**: no go.d collector runs unless named. Nothing hs or EngineLink reads comes from go.d (CPU, RAM, swap, PSI, disk and the alarms are the built-in proc plugin's). Installed by **`netdata-tune`**; the `netdata` check warns while `/etc/netdata/go.d.conf` differs from the repo.
- **New installs take the stable channel** (`kickstart.sh --stable-channel`). The fleet's boxes are on the installer's default nightly and update themselves every day, which is how the loop reached them overnight. Moving an existing box off nightly is a reinstall and is not an operation yet.
- **Mail only for criticals.** Netdata mailed root (tuotanto@ through `/etc/aliases`) about 28 times a day across the fleet; of 64 memory-pressure warnings in two weeks, 63 cleared within five minutes. **`templates/netdata/health_alarm_notify.conf`** sets `DEFAULT_RECIPIENT_EMAIL="root|critical"`: critical alarms and their recovery are mailed, warnings are not. Netdata's `alarm-notify.sh` sources the stock file and then `/etc/netdata/health_alarm_notify.conf`, on every notification, so the one line is the whole override and no reload is needed. Warnings stay in the API, so EngineLink's alarm list is unchanged. Installed by **`netdata-alarms`**; the `netdata.alarms` check warns while it differs.
- **`delay: up`** on `hs_ram_pressure` (2 min) and `hs_ram_stall` (1 min): the notification waits, the alarm does not (REFERENCE.md, *Alert line delay*).


## 2026-10-21: PHP's security releases install themselves

PHP pre-announced a critical security release for 2026-10-21 14:00 UTC (two CVSS 9.2 issues; Kyberturvallisuuskeskus 2026-37). Every box ran PHP 8.3 from packages.sury.org — Hestia's installer adds it — at 8.3.30/8.3.31 while 8.3.35 was out: `unattended-upgrades` was security-only, which means Debian's security origin, and Sury's packages are never in it. PHP only moved when someone ran apt by hand.

- **`hs op unattended php=sury`** installs `templates/apt/52unattended-upgrades-sury` → `/etc/apt/apt.conf.d/`: `Origins-Pattern "origin=deb.sury.org"` (entries add up across files, so 50unattended-upgrades stays the package's own). Sury's PHP and Apache repositories share that origin and carry no label, so the same file puts `apache2` (a prefix: unattended-upgrades does `re.match` on the name) and Sury's two Apache modules, `libapache2-mod-md` and `libapache2-mod-proxy-uwsgi`, on `Package-Blacklist`; a plain `libapache2-` would also have held back Debian's `libapache2-mod-fcgid`, which Hestia installs. Apache waits for the monthly round: its security releases have changed behaviour before (2.4.60's mod_rewrite, 2024) and nginx is in front of it. Within one PHP version Sury ships upstream's patch releases; 8.3 is security-only upstream. A new PHP version is a separate package and never arrives this way. php-fpm restarts for a second or two when it installs.
- **At night.** Debian's `apt-daily-upgrade.timer` fires at 06:00 + up to 60 min local time — business hours. `templates/apt/apt-daily-upgrade-night.conf` (timer drop-in `hs-night.conf`) moves it to 01:00 UTC + up to 30 min, and `apt-daily-upgrade-refresh.conf` (service drop-in `hs-refresh.conf`) runs `apt-get update` first: `apt-daily.timer` refreshes at a random time within 12 h, so an evening release could otherwise wait a day.
- **`updates.unattended`** warns (`cause: sury`, fix `hs op unattended php=sury`) when a Sury PHP source is configured and no apt.conf.d file allows its origin; once allowed, the OK line reads "security-only + PHP from Sury".
- Tested on hzdemolink before the change: with the origin added, `unattended-upgrade --dry-run` picked the php8.3-* packages (8.3.33 → 8.3.35) and Sury's apache2 packages; the blacklist is what keeps the latter out.

- **nginx too (`nginx=auto`).** nginx comes from nginx.org's mainline repository (origin and label `nginx`), so it was in the same place: on 2026-10-21 six of nine boxes ran 1.29.5–1.31.1, open to CVE-2026-42533 (RCE with a public exploit since July; fixed in 1.30.4/1.31.3), and none had 1.31.7. `templates/apt/53unattended-upgrades-nginx` allows `origin=nginx,label=nginx`. The package's postinst runs `/etc/init.d/nginx upgrade`: `nginx -t`, then USR2 (new master beside the old one) and QUIT to the old master — no dropped connections. A failed config test leaves the old binary serving while dpkg says the new one is installed, so **`updates.nginx-binary`** warns when the master's `/proc/<pid>/exe` is `(deleted)`. The panel's `hestia-nginx`/`hestia-php` come from apt.hestiacp.com and are not covered.
- **One warning for both.** `updates.unattended` now says which vendor repositories are missing (`cause: vendor`, fix `hs op unattended php=sury nginx=auto`) and, once covered, reads "security-only + PHP from Sury + nginx".
- **"Last ran" ignored dry runs only by luck.** A dry run logs the same "All upgrades installed", so the op's own dry run counted as a run. `lastUnattendedRun` now takes the end of the newest run that was not a dry run and reached "All upgrades installed" or "No packages found"; a lock failure is not a run.
- **The real run on hzdemolink** (`unattended-upgrade -v`, 2026-10-21 11:19): 19 php8.3-* packages 8.3.33 → 8.3.35 in 43 s, apache2* reported blacklisted, the site served 8.3.35 afterwards, every domain's status unchanged. php8.3-fpm restarted twice (the package, then its dpkg trigger), 0.2 s and 0.3 s down; two of 188 half-second probes got a 503. nginx the same way (11:22): 1.31.3 → 1.31.7 in 9 s, new master on `/usr/sbin/nginx`, `updates.nginx-binary` OK; one of 60 probes (0.2 s apart) got no response at the swap (11:22:37.1, right after "using inherited sockets"), the rest 200 — near-seamless, not seamless. Starting `apt-daily-upgrade.service` by hand right after the morning run did nothing: apt.systemd.daily compares the calendar day of `/var/lib/apt/periodic/upgrade-stamp`, so it runs once per day — the 01:00 UTC timer is always a new day.

- **Config-file prompts skip whole package sets.** web1 (unattended-upgrades never ran there) logged "Package php8.3-fpm has conffile prompt and needs to be upgraded manually" and left every php8.3-* package at 8.3.30: Hestia rewrites `php-fpm.conf`, and the package's copy changed between 8.3.30 and 8.3.35. unattended-upgrades never answers such a question; it only stops checking when dpkg's options include `--force-confold`/`--force-confnew` (`dpkg_conffile_prompt()`). `templates/apt/51unattended-upgrades-keep-config` sets `--force-confdef` + `--force-confold`, as `updates-apply` always did: local files win, untouched ones take the package's. It applies to manual apt runs too.

- **One dpkg run.** alavus's round restarted php8.3-fpm six times in 51 s (unattended-upgrades' default `MinimalSteps` installs in small steps, and each step with a PHP extension restarts the pool); the live site answered 503 to 8 of 59 probes. The keep-config file also sets `Unattended-Upgrade::MinimalSteps "false"`.

**Switching a site's PHP version (same test).** `v-add-web-php 8.4` (what `php-add-version` runs) took 26 s and moved nothing: the `php` alternative stays where Hestia's installer pinned it (manual mode), and a domain on the `default` backend keeps the pool it has. Switching between explicit templates (`v-change-web-domain-backend-tpl USER DOMAIN PHP-8_4`, and back with `PHP-8_3`) takes about a second. **Never switch back to `default`:** `prepare_web_backend` keeps the pool in the version it is in but names the socket after the system default (`listen = /run/php/php%backend_version%-fpm-%domain%.sock`), so the 8.4 pool listened on `php8.3-fpm-<domain>.sock`; the next switch to PHP-8_3 restarted php8.3-fpm while php8.4-fpm still held that socket, php8.3-fpm refused to start ("Another FPM instance seems to already listen") and every 8.3 site on hzdemolink answered 503 for 17 s, until php8.4-fpm was restarted. A switch operation, when hs gets one, uses explicit templates only and checks every php-fpm unit afterwards.

## 2026-11-30: scanner jail counts gateway errors, and a bait jail

On web1 one address sent 150 secret-file probes a minute at rtl-saatio.fi for 11 minutes (`/secrets.json`, `/wp-config.php.bak`, `/id_rsa`, `/claude_desktop_config.json` …). The site's 8 PHP workers filled, CPU pressure sat at 99% (`hs_cpu_pressure` critical), and `vl-scanner` never banned it: 1330 of its 1647 answers were 504 and 313 were 301 (it came in over http), so the jail counted 3 hits.

- **`vl-scanner` counts 502/503/504 too.** Replayed on the day's log it bans two minutes in. Over two days of web1's logs one other address got 10 or more such answers (19), far under the 40.
- **`vl-bait`** (`templates/fail2ban/vl-bait-*.conf`): 3 requests for secret files in 10 minutes → http/https banned for a day, doubling up to a week, whatever the answers were. Replayed: the scanner is banned 7 seconds in; 1091 matches from 39 addresses in two days, none answered 200 or 302 and none sent from wp-admin; 14 of the 34 addresses over the line had escaped `vl-scanner`. `/config/<name>.json|yml|js` counts only at the site root, and the query string never counts.
- **One operation.** `hs op f2b-scanner-jail` installs both jails, `hs f2b repair` gives `vl-bait` the self-ban guard, and `fail2ban` warns "no bait jail" on a box that has the scanner jail without it, so the operation is offered again there and brings the scanner filter up to date in the same run. The `[recidive]` exclusion for both lives in `vl-scanner-jail.conf`: a second `ignoreregex` in the bait jail's file would replace it, not add to it.
- **The WordPress jail counts failed logins only.** Its filter counted every POST to wp-login.php, so ten logins in an hour from one office address were a day's ban. WordPress answers a failed login with 200 and a successful one with 302; the wp-login line now asks for the 200. xmlrpc.php answers 200 either way and still counts always. `hs f2b repair` rewrites the old line on boxes that have it, so the `f2b-scanner-jail` run above carries this too. On web1 the two days before the change held 491 login POSTs, all failed, and no banned address had a successful login.
