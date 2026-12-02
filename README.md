# golighthouse

A single, self-contained Go binary that audits a whole website from the
command line, built for both people and scripts or agents:

- **Lighthouse on every page**: finds the pages from the sitemap (or by following links) and runs the Lighthouse CLI on each one, then reports per-page scores, site-wide averages and the audits that fail most often
- **AI agent-readiness checks**: every check of Cloudflare's [Is Your Site Agent-Ready?](https://isitagentready.com) scanner, run from your own machine, with the same score, level and per-check evidence
- **Per-page agent checks**: Markdown negotiation, Markdown alternates, Link headers and WebMCP tools on every page, not only the homepage
- **Fix instructions**: each failing check says what to change, and `--prompt` prints the lot as Markdown for a coding agent
- **Reports**: one HTML page, Markdown, JSON, and Lighthouse's own report for every page
- **CI thresholds**: `--min-score performance=80`, `--min-agent-score 90`, `--min-level 4` with a distinct exit code
- **Nothing else to install**: Node.js, Lighthouse and Chrome are found on the machine or downloaded into golighthouse's own cache on first use
- `--json` on every command, and an MCP server (`golighthouse mcp`) for AI apps

```console
$ golighthouse agent littlebirdelectronics.com.au
Agent readiness  https://littlebirdelectronics.com.au/
Score 92/100   Level 5 of 5: Agent-Native

Discoverability  3/4  75
  ✓ pass  robots.txt                       robots.txt exists with valid format
  ✓ pass  Sitemap                          sitemap.xml exists with valid structure
  ✓ pass  Link headers                     Found agent-useful Link relations: service-desc, describedby
  ✗ fail  DNS for AI Discovery (DNS-AID)   DNS for AI Discovery (DNS-AID) records found, but DNSSEC was not validated
            fix: Publish ServiceMode SVCB (or HTTPS) records under the _agents namespace ...
...
```

## Install

On Linux or macOS, x86_64 or ARM64, with the install script. It downloads
the right static binary from the latest release, checks its SHA-256, and
installs it into `~/.local/bin` (or `/usr/local/bin` when run as root):

```sh
curl -fsSL https://raw.githubusercontent.com/schappim/golighthouse/main/install.sh | bash
```

Add options after `bash -s --`: `--dir DIR`, `--version 0.1.0`, or `--skill`
to also install the AI-agent skill (see below).

With Homebrew (macOS or Linux):

```sh
brew tap schappim/golighthouse
brew trust schappim/golighthouse     # newer Homebrew asks you to trust third-party taps
brew install golighthouse
```

From source (Go 1.27+):

```sh
make install            # static binary in ~/.local/bin/golighthouse
make dist               # cross-compiled binaries for macOS, Linux and Windows in dist/
```

Prebuilt binaries for Linux (x86_64, ARM64), macOS (Intel, Apple Silicon) and
Windows are attached to each [release](https://github.com/schappim/golighthouse/releases).

### What it needs at run time

The agent-readiness checks are plain HTTP and DNS-over-HTTPS and need
nothing. One check, WebMCP, loads the page in headless Chrome; without a
Chrome it is reported as "not checked" and left out of the score.

Lighthouse is a Node.js program that drives Chrome. golighthouse sorts that
out by itself the first time you run `scan` or `lighthouse`:

| Tool | Where it comes from |
|---|---|
| Node.js | the `node` on your `PATH` if it is new enough for Lighthouse, otherwise the current LTS from nodejs.org, checked against the release's SHA-256 sums |
| Lighthouse | installed with npm into the cache |
| Chrome | an installed Chrome, Chromium, Edge or Brave (or `CHROME_PATH`), otherwise [Chrome for Testing](https://googlechromelabs.github.io/chrome-for-testing/) |

Everything goes into one cache directory (`~/Library/Caches/golighthouse`
on macOS, `~/.cache/golighthouse` on Linux; change it with `--home` or
`GOLIGHTHOUSE_HOME`). Nothing is installed globally. `golighthouse doctor`
shows what will be used, and `golighthouse setup` does the downloads ahead
of time, for example when building a CI image.

## Usage

```sh
# Everything: agent readiness, per-page agent checks, Lighthouse on every page
golighthouse scan example.com
golighthouse scan example.com --per-section 3 --open     # sample 3 pages per top-level path
golighthouse scan example.com --resume                   # continue an interrupted run

# Agent readiness only (a few seconds)
golighthouse agent example.com
golighthouse agent example.com -v                        # the evidence behind every check
golighthouse agent example.com --prompt                  # fix list for a coding agent
golighthouse agent example.com --only dnsAid,webMcp      # re-check after a fix
golighthouse agent example.com --all-pages               # Markdown negotiation etc. on every page

# Lighthouse only
golighthouse lighthouse example.com
golighthouse lighthouse example.com/pricing --page       # one page
golighthouse lighthouse example.com --preset desktop --categories performance,seo
golighthouse lighthouse example.com --include '/blog/*' --workers 2

# Which pages would be audited?
golighthouse pages example.com
golighthouse pages example.com --source crawl --depth 2 > pages.txt
golighthouse lighthouse example.com --urls-file pages.txt

# Reference
golighthouse checks                                      # every agent check and its id
golighthouse doctor                                      # Node.js, Lighthouse and Chrome in use
```

A URL without a scheme is taken as `https://`.

### Choosing pages

Pages come from the sitemaps listed in `robots.txt` (or `/sitemap.xml`),
following sitemap indexes and `.gz` files. A site without a sitemap is
crawled by following same-site links, obeying `robots.txt`.

| Flag | Effect |
|---|---|
| `--source auto\|sitemap\|crawl\|both` | where pages come from (default `auto`: sitemap, else crawl) |
| `--sitemap URL` | read this sitemap instead |
| `--depth N` | how many links deep to crawl (default 3) |
| `-n`, `--max-pages N` | audit at most N pages |
| `--per-section N` | at most N pages per top-level path, e.g. 3 of `/products/*`: a quick way to cover every template of a big site |
| `--include GLOB`, `--exclude GLOB` | filter by path; `*` matches anything |
| `--urls-file FILE` | use this list (one URL per line, `-` for stdin) |

The report separates **failed audits**, which lower a category score, from
**suggestions**: Lighthouse's unweighted insights (for example
"Render-blocking requests"), which a page scoring 100 can still have.

### Fix list for a coding agent

Every run writes `fixes.md`, and `--prompt` prints it instead of the summary:

```sh
golighthouse scan example.com --per-section 3 --prompt > fixes.md
golighthouse lighthouse example.com/pricing --page --prompt | pbcopy
```

It lists the failing agent-readiness checks, then each failed Lighthouse
audit and suggestion with Lighthouse's explanation and documentation link,
the pages affected, the evidence (the URLs, elements with their CSS selector
and HTML snippet, source locations, sizes and estimated savings), a `jq`
command for the full detail in Lighthouse's own report, and a command to
verify the fix. Pages that share the same evidence are grouped, so a problem
in a shared layout appears once.

Lighthouse takes 10 to 30 seconds a page, so a large site takes hours.
Ctrl-C stops cleanly and writes the report for what finished; `--resume`
picks up where it stopped by reusing the reports already on disk.

### Lighthouse options

`--preset mobile|desktop`, `--categories`, `--workers N` (parallel pages;
more than one makes performance scores less reliable), `--page-timeout`,
`--retries`, `--html=false` to skip the per-page HTML reports,
`--lighthouse-version 13.6.0` to pin a version, and
`--lighthouse-arg=--throttling-method=provided` to pass anything else
straight to the Lighthouse CLI.

### Thresholds and exit codes

```sh
golighthouse scan example.com --min-score performance=80,seo=95 --min-agent-score 90 --min-level 4
```

| Exit code | Meaning |
|---|---|
| 0 | success |
| 1 | error (site unreachable, Lighthouse could not be set up...) |
| 2 | bad flags or arguments |
| 3 | the run worked, but a `--min-*` threshold was not met |

### Reports

`scan` and `lighthouse` write to `./golighthouse-report/<host>/` (change
with `-o`); `agent` writes there only when given `-o`.

```
report.html      everything on one page
report.md        the same as Markdown
fixes.md         failures and suggestions with their evidence, for a coding agent
summary.json     the full result, as printed by --json
lighthouse/      Lighthouse's own JSON and HTML report for every page
```

### JSON output

Every command takes `--json`, which prints the result on stdout and keeps
progress on stderr (`-q` silences it). Errors are printed as
`{"error": "..."}`.

```sh
golighthouse agent example.com --json | jq '.agent | {score, level, levelName}'
golighthouse agent example.com --json | jq -r '.agent.checks[][] | select(.status=="fail") | "\(.id): \(.message)"'
golighthouse lighthouse example.com --json | jq -r '.lighthouse.pages[] | [.scores.performance, .url] | @tsv' | sort -n
```

## The agent-readiness checks

`golighthouse checks` lists them with their ids. Scored checks make up the
percentage; optional ones are reported but never lower it.

| Category | Checks |
|---|---|
| Discoverability | `robotsTxt`, `sitemap`, `linkHeaders`, `dnsAid` |
| Content | `markdownNegotiation`, `searchForAgents` (optional), `llmsTxt` and `llmsFullTxt` (optional) |
| Bot Access Control | `robotsTxtAiRules`, `contentSignals`, `webBotAuth` |
| API, Auth, MCP & Skill Discovery | `apiCatalog`, `mcpServerCard`, `agentSkills`, `webMcp`, `ard`, and optional `oauthDiscovery`, `oauthProtectedResource`, `authMd`, `a2aAgentCard`, `personalAgentProtocol` |
| Commerce (own score, only for shops) | `x402`, `mpp`, `ucp`, `acp`, `ap2` (optional) |

Levels follow Cloudflare's scale:

| Level | Name | Needs |
|---|---|---|
| 0 | Not Ready | fewer than 2 of robots.txt, sitemap, Link headers |
| 1 | Basic Web Presence | 2 of those 3 |
| 2 | Bot-Aware | plus AI bot rules and Content Signals |
| 3 | Agent-Readable | plus Markdown negotiation |
| 4 | Agent-Integrated | plus one of MCP Server Card, A2A Agent Card, Agent Skills, API catalog |
| 5 | Agent-Native | plus two of: Web Bot Auth, all four integrations, auth metadata |

How this relates to Cloudflare's scanner:

- The checks, their pass conditions, the score and the levels were
  matched against Cloudflare's public API on real sites. They are an
  independent implementation, so an edge case can differ, and Cloudflare
  changes its scanner over time.
- golighthouse runs from your machine, so it also works on staging sites,
  `localhost` and anything behind a VPN.
- `llmsTxt` and `llmsFullTxt` are extras that Cloudflare documents but does
  not score.
- Some failures say more than Cloudflare's: for example whether x402
  requirements were found in the wrong place, or `x-payment-info` exists
  but is shaped wrongly.
- WebMCP: where Chrome has no native `modelContext` yet, golighthouse
  supplies a stand-in before the page's scripts run, so pages that
  feature-detect the API still register their tools. The report says when
  that happened.
- The DNS checks use DNS-over-HTTPS (Cloudflare, then Google; override with
  `--doh-resolver`). The x402 check also asks Coinbase's public Bazaar
  listing whether the site is listed.

## MCP server

`golighthouse mcp` serves golighthouse as a [Model Context Protocol](https://modelcontextprotocol.io)
server over stdio, for AI apps that can't run commands themselves, such as
Claude Desktop:

```json
{
  "mcpServers": {
    "golighthouse": { "command": "/opt/homebrew/bin/golighthouse", "args": ["mcp"] }
  }
}
```

Use the full path to the binary (`command -v golighthouse`). Tools:
`agent_scan`, `agent_fix_prompt`, `lighthouse_page`, `lighthouse_site`,
`lighthouse_fix_prompt`,
`site_scan`, `list_pages`, `list_checks` and `doctor`. Each runs the
matching CLI command and returns its JSON.

## AI agents

`skills/golighthouse/SKILL.md` is an [Agent Skills](https://agentskills.io)
skill that teaches any coding agent (Claude Code, Codex, Gemini CLI, Cursor,
OpenCode...) to audit a site with golighthouse and work through the fixes.
`make install-skill` links it into `~/.agents/skills/golighthouse` and from
there into each agent's skills folder; `install.sh --skill` downloads it.

## Notes

- golighthouse identifies itself as `golighthouse/<version>` in its own HTTP
  requests (`--user-agent` changes it). Lighthouse and the WebMCP check use
  Chrome's own user agent.
- Auditing a site sends it real traffic: one Lighthouse run loads a page
  and all its assets. Audit sites you run or have permission to test.
- On Linux as root (containers, CI), Chrome is started with `--no-sandbox`,
  because its sandbox refuses to run there. Set `GOLIGHTHOUSE_NO_SANDBOX=1`
  to force that elsewhere.

## Layout

```
cmd/golighthouse     main package
internal/cli         commands (cobra) and the MCP server
internal/agentready  the agent-readiness checks, scoring and levels
internal/browser     headless Chrome over the DevTools protocol (WebMCP)
internal/crawl       page discovery: sitemaps and link crawling
internal/lighthouse  runs the Lighthouse CLI and summarises its reports
internal/toolchain   finds or installs Node.js, Lighthouse and Chrome
internal/report      terminal, Markdown and HTML output
internal/httpx       HTTP client with caching and body limits
internal/htmlx       HTML parsing helpers
skills/golighthouse  Agent Skills skill (SKILL.md) for AI agents
```

## License

MIT
