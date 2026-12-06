package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"golighthouse/internal/agentready"
	"golighthouse/internal/report"
	"golighthouse/internal/toolchain"
)

func (a *app) newSite(url string) *report.Site {
	return &report.Site{Tool: "golighthouse", Version: a.version, URL: url, GeneratedAt: now(), Failures: []string{}}
}

// finish writes the report files, prints the result and turns unmet
// thresholds into exit code 3.
func (a *app) finish(site *report.Site, outDir string, open bool, text func()) error {
	site.Passed = len(site.Failures) == 0
	if outDir != "" {
		site.OutputDir = outDir
		if err := report.Write(outDir, site); err != nil {
			return fmt.Errorf("could not write the report: %w", err)
		}
	}
	if a.jsonOut {
		if err := a.printJSON(site); err != nil {
			return err
		}
	} else {
		text()
		if outDir != "" && !a.promptOut {
			a.printf("\nReport: %s\n", filepath.Join(outDir, "report.html"))
			a.printf("        %s, %s\n", filepath.Join(outDir, "report.md"), filepath.Join(outDir, "summary.json"))
			a.printf("Fixes:  %s  (give this to a coding agent, or print it with --prompt)\n", filepath.Join(outDir, "fixes.md"))
		}
	}
	if open && outDir != "" {
		openInBrowser(filepath.Join(outDir, "report.html"))
	}
	if !site.Passed {
		return thresholdError{errors.New(strings.Join(site.Failures, "; "))}
	}
	return nil
}

func (a *app) scanCmd() *cobra.Command {
	var df discoverFlags
	var af agentFlags
	var lf lhFlags
	var sf auditFlags
	var qf quantumFlags
	var outDir string
	var open, skipAudit bool
	cmd := &cobra.Command{
		Use:   "scan URL",
		Short: "Run Lighthouse and the agent-readiness checks across every page of a site",
		Long: `scan finds the pages of a site (sitemap first, then by following links),
runs the agent-readiness checks on the URL you give, runs the per-page agent
checks and Lighthouse on every page, and writes an HTML, Markdown and JSON
report. With --quantum it also runs the post-quantum readiness checks of
golighthouse quantum on the site's TLS endpoint and its third-party hosts.

A whole site can take a while: Lighthouse needs 10-30 seconds per page. Use
--max-pages or --per-section to sample, and --resume to continue a run that
was interrupted.`,
		Example: `  golighthouse scan example.com
  golighthouse scan example.com --per-section 3 --preset desktop --open
  golighthouse scan example.com --quantum --min-quantum 80
  golighthouse scan example.com --min-score performance=80 --min-level 4   # for CI`,
		Args: exactArgs(1, "a URL"),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := agentready.NormalizeURL(args[0])
			if err != nil {
				return usageError{err}
			}
			if err := af.validate(); err != nil {
				return err
			}
			thresholds, err := lf.validate()
			if err != nil {
				return err
			}
			if err := sf.validate(); err != nil {
				return err
			}
			if err := qf.validate(); err != nil {
				return err
			}
			qf.noPartners = sf.noExternal
			ctx := cmd.Context()
			if outDir == "" {
				outDir = defaultOutDir(target)
			}
			site := a.newSite(target.String())
			// Set up the tools first: a missing toolchain should fail
			// before any time is spent scanning.
			tools, err := a.ensureTools(ctx, &lf)
			if err != nil {
				return err
			}
			site.Toolchain = tools
			if site.Discovery, err = a.discover(ctx, target, &df); err != nil {
				return err
			}
			br, note, closeBrowser := a.startBrowser(ctx, &af, tools.Chrome)
			site.Agent = a.runAgent(ctx, target, &af, br, note)
			site.Agent.Pages = a.runAgentPages(ctx, site.Discovery.Pages, &af, br)
			closeBrowser()
			site.Failures = append(site.Failures, agentFailures(site.Agent, &af)...)

			if !skipAudit {
				site.Audit = a.runAudit(ctx, target, site.Discovery, &sf)
				site.Failures = append(site.Failures, auditFailures(site.Audit, &sf)...)
			}
			if qf.enabled && ctx.Err() == nil {
				site.Quantum = a.runQuantum(ctx, target, &qf)
				site.Failures = append(site.Failures, quantumFailures(site.Quantum, &qf)...)
			}

			site.Lighthouse = a.runLighthouse(ctx, site.Discovery.Pages, outDir, &lf, thresholds, tools)
			site.Failures = append(site.Failures, lighthouseFailures(site.Lighthouse)...)
			if ctx.Err() != nil {
				site.Failures = append(site.Failures, "the run was interrupted; results are partial (re-run with --resume to continue)")
			}
			return a.finish(site, outDir, open, func() {
				if a.promptOut {
					a.printf("%s", report.Fixes(site))
					return
				}
				p := a.painter()
				report.AgentText(a.out, site.Agent, p, false)
				a.printf("\n")
				if site.Audit != nil {
					report.AuditText(a.out, site.Audit, p, 3)
					a.printf("\n")
				}
				if site.Quantum != nil {
					report.QuantumText(a.out, site.Quantum, p, false)
					a.printf("\n")
				}
				report.LighthouseText(a.out, site.Lighthouse, p, 25)
			})
		},
	}
	df.add(cmd)
	af.add(cmd)
	lf.add(cmd)
	sf.add(cmd)
	qf.addOption(cmd)
	cmd.Flags().BoolVar(&skipAudit, "skip-audit", false, "leave out the technical SEO site audit")
	cmd.Flags().StringVarP(&outDir, "output", "o", "", "directory for the report (default: ./golighthouse-report/<host>)")
	cmd.Flags().BoolVar(&open, "open", false, "open the HTML report in a browser when done")
	cmd.Flags().BoolVar(&a.promptOut, "prompt", false, "print the fix list (failures and suggestions with their evidence) as Markdown, to give to a coding agent")
	return cmd
}

func (a *app) agentCmd() *cobra.Command {
	var df discoverFlags
	var af agentFlags
	var outDir string
	var allPages, prompt, verbose, withOptional, open bool
	cmd := &cobra.Command{
		Use:     "agent URL",
		Aliases: []string{"agent-ready", "ready"},
		Short:   "Check how ready a site is for AI agents",
		Long: `agent runs the checks of Cloudflare's "Is Your Site Agent-Ready?" scanner
(https://isitagentready.com) from your own machine, and gives the same
score, level and per-check results:

  Discoverability   robots.txt, sitemap, Link headers, DNS-AID
  Content           Markdown negotiation, Search for Agents, llms.txt
  Bot access        AI bot rules, Content Signals, Web Bot Auth
  Discovery         API catalog, OAuth, Protected Resource, Auth.md, MCP
                    Server Card, A2A Agent Card, Agent Skills, WebMCP, ARD,
                    Personal Agent Protocol
  Commerce          x402, MPP, UCP, ACP, AP2

The WebMCP check loads the page in headless Chrome. Everything else is
plain HTTP and DNS-over-HTTPS, so this command needs no downloads.

With --all-pages, the checks that can differ between pages (Markdown
negotiation, Link headers and, with --page-webmcp, WebMCP) run on every
page of the site.`,
		Example: `  golighthouse agent example.com
  golighthouse agent example.com -v                  # show the evidence for every check
  golighthouse agent example.com --prompt            # Markdown fix list for a coding agent
  golighthouse agent example.com --only dnsAid,webMcp
  golighthouse agent example.com --all-pages --max-pages 200
  golighthouse agent example.com --json | jq '.agent.score, .agent.level'`,
		Args: exactArgs(1, "a URL"),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := agentready.NormalizeURL(args[0])
			if err != nil {
				return usageError{err}
			}
			if err := af.validate(); err != nil {
				return err
			}
			ctx := cmd.Context()
			site := a.newSite(target.String())
			if allPages {
				if site.Discovery, err = a.discover(ctx, target, &df); err != nil {
					return err
				}
			}
			br, note, closeBrowser := a.startBrowser(ctx, &af, "")
			defer closeBrowser()
			site.Agent = a.runAgent(ctx, target, &af, br, note)
			if allPages {
				site.Agent.Pages = a.runAgentPages(ctx, site.Discovery.Pages, &af, br)
			}
			site.Failures = append(site.Failures, agentFailures(site.Agent, &af)...)
			if prompt && !a.jsonOut {
				a.printf("%s", site.Agent.FixPrompt(withOptional))
				site.Passed = len(site.Failures) == 0
				if !site.Passed {
					return thresholdError{errors.New(strings.Join(site.Failures, "; "))}
				}
				return nil
			}
			return a.finish(site, outDir, open, func() {
				report.AgentText(a.out, site.Agent, a.painter(), verbose)
			})
		},
	}
	af.add(cmd)
	df.add(cmd)
	fl := cmd.Flags()
	fl.BoolVar(&allPages, "all-pages", false, "also run the per-page checks on every page of the site")
	fl.BoolVar(&prompt, "prompt", false, "print fix instructions for the failing checks as Markdown, to paste into a coding agent")
	fl.BoolVar(&withOptional, "include-optional", false, "with --prompt, include failing optional checks too")
	fl.BoolVarP(&verbose, "verbose", "v", false, "show the evidence behind every check")
	fl.StringVarP(&outDir, "output", "o", "", "also write report.html, report.md and summary.json into this directory")
	fl.BoolVar(&open, "open", false, "with --output, open the HTML report when done")
	return cmd
}

func (a *app) lighthouseCmd() *cobra.Command {
	var df discoverFlags
	var lf lhFlags
	var outDir string
	var onePage, open bool
	cmd := &cobra.Command{
		Use:     "lighthouse URL",
		Aliases: []string{"lh"},
		Short:   "Run Lighthouse on every page of a site",
		Long: `lighthouse finds the pages of a site and runs the Lighthouse CLI on each
one, then reports per-page scores, site-wide averages and the audits that
fail most often.

Lighthouse, Node.js and Chrome are found on the machine or downloaded into
golighthouse's cache on first use (see: golighthouse doctor).`,
		Example: `  golighthouse lighthouse example.com
  golighthouse lighthouse example.com/pricing --page          # just this page
  golighthouse lighthouse example.com --include '/blog/*' --preset desktop
  golighthouse lighthouse example.com --categories performance,seo --min-score performance=85
  golighthouse lighthouse example.com --resume                # continue an interrupted run`,
		Args: exactArgs(1, "a URL"),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := agentready.NormalizeURL(args[0])
			if err != nil {
				return usageError{err}
			}
			thresholds, err := lf.validate()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if outDir == "" {
				outDir = defaultOutDir(target)
			}
			site := a.newSite(target.String())
			tools, err := a.ensureTools(ctx, &lf)
			if err != nil {
				return err
			}
			site.Toolchain = tools
			pages := []string{target.String()}
			if !onePage {
				if site.Discovery, err = a.discover(ctx, target, &df); err != nil {
					return err
				}
				pages = site.Discovery.Pages
			}
			site.Lighthouse = a.runLighthouse(ctx, pages, outDir, &lf, thresholds, tools)
			site.Failures = append(site.Failures, lighthouseFailures(site.Lighthouse)...)
			if ctx.Err() != nil {
				site.Failures = append(site.Failures, "the run was interrupted; results are partial (re-run with --resume to continue)")
			}
			return a.finish(site, outDir, open, func() {
				if a.promptOut {
					a.printf("%s", report.Fixes(site))
					return
				}
				report.LighthouseText(a.out, site.Lighthouse, a.painter(), 40)
			})
		},
	}
	df.add(cmd)
	lf.add(cmd)
	fl := cmd.Flags()
	fl.BoolVar(&onePage, "page", false, "audit only the URL given, not the whole site")
	fl.StringVarP(&outDir, "output", "o", "", "directory for the report (default: ./golighthouse-report/<host>)")
	fl.BoolVar(&open, "open", false, "open the HTML report in a browser when done")
	fl.BoolVar(&a.promptOut, "prompt", false, "print the fix list (failures and suggestions with their evidence) as Markdown, to give to a coding agent")
	return cmd
}

func (a *app) pagesCmd() *cobra.Command {
	var df discoverFlags
	cmd := &cobra.Command{
		Use:   "pages URL",
		Short: "List the pages of a site that would be audited",
		Long: `pages prints the page list the other commands would use, one URL per
line, so you can check the filters before a long run or feed the list back
with --urls-file.`,
		Example: `  golighthouse pages example.com
  golighthouse pages example.com --source crawl --depth 2
  golighthouse pages example.com --exclude '/tags/*' --per-section 5 > pages.txt`,
		Args: exactArgs(1, "a URL"),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := agentready.NormalizeURL(args[0])
			if err != nil {
				return usageError{err}
			}
			res, err := a.discover(cmd.Context(), target, &df)
			if err != nil {
				return err
			}
			if a.jsonOut {
				return a.printJSON(res)
			}
			for _, p := range res.Pages {
				a.printf("%s\n", p)
			}
			for _, n := range res.Notes {
				a.progressf("%s", n)
			}
			return nil
		},
	}
	df.add(cmd)
	return cmd
}

func (a *app) checksCmd() *cobra.Command {
	var auditList, quantumList bool
	cmd := &cobra.Command{
		Use:   "checks",
		Short: "List every agent-readiness check, or with --audit every site audit issue, or with --quantum every quantum-readiness check",
		Long:  "checks lists the agent-readiness checks with their ids (for --only and --skip), whether they count toward the score, and the standard each one follows.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if auditList && quantumList {
				return usageErrorf("give --audit or --quantum, not both")
			}
			if auditList {
				return a.auditCatalog()
			}
			if quantumList {
				return a.quantumCatalog()
			}
			all := agentready.Checks()
			if a.jsonOut {
				return a.printJSON(map[string]any{"checks": all, "levels": agentready.LevelNames})
			}
			p := a.painter()
			for _, cat := range agentready.Categories {
				a.printf("%s\n", p.Bold(cat.Title))
				for _, c := range all {
					if c.Category != cat.ID {
						continue
					}
					kind := "scored"
					if !c.Scored {
						kind = "optional"
					}
					if c.Browser {
						kind += ", needs Chrome"
					}
					a.printf("  %-24s %s %s\n", c.ID, c.Summary, p.Dim("("+kind+")"))
				}
				a.printf("\n")
			}
			a.printf("%s\n", p.Bold("Readiness levels"))
			for i, name := range agentready.LevelNames {
				a.printf("  %d  %s\n", i, name)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&auditList, "audit", false, "list the issues of the site audit (golighthouse audit) instead, including the ones it cannot check")
	cmd.Flags().BoolVar(&quantumList, "quantum", false, "list the post-quantum readiness checks (golighthouse quantum) instead")
	return cmd
}

func toolLines(t *toolchain.Tools) [][2]string {
	or := func(s, missing string) string {
		if s == "" {
			return missing
		}
		return s
	}
	node := or(t.Node, "not found (will be downloaded)")
	if t.Node != "" {
		node = fmt.Sprintf("%s (%s, %s)", t.Node, t.NodeVersion, t.NodeSource)
	}
	lh := "not installed (will be installed with npm)"
	if t.LighthouseCLI != "" {
		lh = fmt.Sprintf("%s (needs Node.js %s)", t.LighthouseVersion, or(t.LighthouseNode, "any"))
	}
	chrome := "not found (Chrome for Testing will be downloaded)"
	if t.Chrome != "" {
		chrome = fmt.Sprintf("%s (%s)", t.Chrome, t.ChromeSource)
	}
	return [][2]string{{"Cache", t.Home}, {"Node.js", node}, {"Lighthouse", lh}, {"Chrome", chrome}}
}

func (a *app) setupCmd() *cobra.Command {
	var update bool
	var version string
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Install what Lighthouse needs (Node.js, Lighthouse, Chrome) into golighthouse's cache",
		Long: `setup makes sure Lighthouse can run, downloading what the machine lacks:

  Node.js     the one on PATH if it is new enough, else the current LTS
              from nodejs.org (checksum verified)
  Lighthouse  installed with npm into the cache
  Chrome      an installed Chrome, Chromium or Edge, else Chrome for Testing

The other commands do this by themselves on first use; setup is for doing
it ahead of time, e.g. when building a CI image. Nothing is installed
outside the cache directory.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := a.toolOptions()
			opts.Update, opts.LighthouseVersion = update, version
			tools, err := toolchain.Ensure(cmd.Context(), opts)
			if err != nil {
				return err
			}
			if a.jsonOut {
				return a.printJSON(tools)
			}
			for _, l := range toolLines(tools) {
				a.printf("%-11s %s\n", l[0], l[1])
			}
			a.printf("Ready.\n")
			return nil
		},
	}
	cmd.Flags().BoolVar(&update, "update", false, "reinstall Lighthouse at the latest (or given) version")
	cmd.Flags().StringVar(&version, "lighthouse-version", "", "Lighthouse version to install (default: latest)")
	return cmd
}

func (a *app) doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Show which Node.js, Lighthouse and Chrome golighthouse will use",
		Long:  "doctor reports what is already available and what the next run would download. It installs nothing.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			tools := toolchain.Inspect(a.toolOptions())
			if a.jsonOut {
				return a.printJSON(tools)
			}
			for _, l := range toolLines(tools) {
				a.printf("%-11s %s\n", l[0], l[1])
			}
			return nil
		},
	}
}
