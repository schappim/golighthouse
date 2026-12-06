package cli

import (
	"context"
	"fmt"
	"net/url"

	"github.com/spf13/cobra"

	"golighthouse/internal/agentready"
	"golighthouse/internal/crawl"
	"golighthouse/internal/report"
	"golighthouse/internal/siteaudit"
)

// auditFlags tune the site audit.
type auditFlags struct {
	noExternal  bool
	maxExternal int
	concurrency int
	minHealth   int
	failOn      string
}

func (f *auditFlags) add(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.BoolVar(&f.noExternal, "no-external", false, "do not request links, images and files on other sites")
	fl.IntVar(&f.maxExternal, "max-external", 2000, "check at most this many different external URLs")
	fl.IntVar(&f.concurrency, "audit-concurrency", 8, "requests in flight during the site audit")
	fl.IntVar(&f.minHealth, "min-health", 0, "exit with code 3 when site health is below this (0-100)")
	fl.StringVar(&f.failOn, "fail-on", "", "exit with code 3 when the audit finds any: error, or warning (which includes errors)")
}

func (f *auditFlags) validate() error {
	if f.minHealth < 0 || f.minHealth > 100 {
		return usageErrorf("--min-health must be between 0 and 100")
	}
	switch f.failOn {
	case "", "error", "warning":
	default:
		return usageErrorf("--fail-on must be error or warning")
	}
	if f.concurrency < 1 || f.concurrency > 64 {
		return usageErrorf("--audit-concurrency must be between 1 and 64")
	}
	return nil
}

func (a *app) userAgentString() string {
	if a.userAgent != "" {
		return a.userAgent
	}
	return "golighthouse/" + a.version + " (+https://github.com/schappim/golighthouse)"
}

func (a *app) runAudit(ctx context.Context, target *url.URL, d *crawl.Result, f *auditFlags) *siteaudit.Report {
	a.progressf("Auditing %d page(s) of %s...", len(d.Pages), target.Host)
	step := max(len(d.Pages)/10, 1)
	return siteaudit.Run(ctx, target, d.Pages, siteaudit.Options{
		UserAgent: a.userAgentString(), Timeout: a.timeout, Concurrency: f.concurrency,
		External: !f.noExternal, MaxExternal: f.maxExternal,
		// A filtered or hand-picked list is not the whole site.
		Sampled:     d.Found > len(d.Pages) || d.Source == "file",
		Sitemaps:    d.Sitemaps,
		FromSitemap: d.Source == "sitemap",
		Log:         a.progressf,
		Progress: func(done, total int) {
			if total >= 50 && (done%step == 0 || done == total) {
				a.progressf("  %d/%d pages", done, total)
			}
		},
	})
}

func auditFailures(rep *siteaudit.Report, f *auditFlags) []string {
	var out []string
	if f.minHealth > 0 && rep.Health < f.minHealth {
		out = append(out, fmt.Sprintf("site health %d is below --min-health %d", rep.Health, f.minHealth))
	}
	switch {
	case f.failOn != "" && rep.Errors > 0:
		out = append(out, fmt.Sprintf("the site audit found %d error(s)", rep.Errors))
	case f.failOn == "warning" && rep.Warnings > 0:
		out = append(out, fmt.Sprintf("the site audit found %d warning(s)", rep.Warnings))
	}
	return out
}

func (a *app) auditCmd() *cobra.Command {
	var df discoverFlags
	var af auditFlags
	var qf quantumFlags
	var outDir string
	var open, onePage, verbose bool
	cmd := &cobra.Command{
		Use:     "audit URL",
		Aliases: []string{"seo", "site-audit"},
		Short:   "Technical SEO audit of every page: errors, warnings and notices",
		Long: `audit fetches every page of a site and checks it the way an SEO site
auditor does: titles, descriptions, headings, canonicals, hreflang, duplicate
content, broken links and images, redirects, robots.txt, the sitemap, HTTPS
and the certificate, JavaScript and CSS files, and AI-search signals such as
llms.txt. Everything is worked out from the site itself; the full list of
issues is in: golighthouse checks --audit.

Issues are errors, warnings or notices. Site health (0-100) is the average
page score: each kind of error on a page costs it 25 points and each kind of
warning 5. Notices are for information.

It needs no downloads. By default it also requests the external links and
files the pages point at, once each; --no-external leaves other sites alone.`,
		Example: `  golighthouse audit example.com
  golighthouse audit example.com --prompt                 # fix list for a coding agent
  golighthouse audit example.com --per-section 5 --no-external
  golighthouse audit example.com/pricing --page -v        # one page, every finding
  golighthouse audit example.com --quantum                # plus post-quantum TLS readiness
  golighthouse audit example.com --fail-on error --min-health 90   # for CI
  golighthouse audit example.com --json | jq '.audit.issues[] | {id, severity, count}'`,
		Args: exactArgs(1, "a URL"),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := agentready.NormalizeURL(args[0])
			if err != nil {
				return usageError{err}
			}
			if err := af.validate(); err != nil {
				return err
			}
			if err := qf.validate(); err != nil {
				return err
			}
			qf.noPartners = af.noExternal
			ctx := cmd.Context()
			site := a.newSite(target.String())
			if onePage {
				site.Discovery = &crawl.Result{Pages: []string{target.String()}, Source: "file", Found: 1}
			} else if site.Discovery, err = a.discover(ctx, target, &df); err != nil {
				return err
			}
			site.Audit = a.runAudit(ctx, target, site.Discovery, &af)
			site.Failures = append(site.Failures, auditFailures(site.Audit, &af)...)
			if qf.enabled && ctx.Err() == nil {
				site.Quantum = a.runQuantum(ctx, target, &qf)
				site.Failures = append(site.Failures, quantumFailures(site.Quantum, &qf)...)
			}
			if ctx.Err() != nil {
				site.Failures = append(site.Failures, "the run was interrupted; results are partial")
			}
			limit := 5
			if verbose {
				limit = 50
			}
			return a.finish(site, outDir, open, func() {
				if a.promptOut {
					a.printf("%s", report.Fixes(site))
					return
				}
				report.AuditText(a.out, site.Audit, a.painter(), limit)
				if site.Quantum != nil {
					a.printf("\n")
					report.QuantumText(a.out, site.Quantum, a.painter(), verbose)
				}
			})
		},
	}
	df.add(cmd)
	af.add(cmd)
	qf.addOption(cmd)
	fl := cmd.Flags()
	fl.BoolVar(&onePage, "page", false, "audit only the given URL instead of the whole site")
	fl.BoolVarP(&verbose, "verbose", "v", false, "list up to 50 findings per issue instead of 5")
	fl.StringVarP(&outDir, "output", "o", "", "also write report.html, report.md, fixes.md and summary.json to this directory")
	fl.BoolVar(&open, "open", false, "with --output, open the HTML report when done")
	fl.BoolVar(&a.promptOut, "prompt", false, "print the fix list (every issue with where it occurs) as Markdown, to give to a coding agent")
	return cmd
}

// auditCatalog prints every issue the audit knows, and the ones it cannot check.
func (a *app) auditCatalog() error {
	if a.jsonOut {
		return a.printJSON(map[string]any{"issues": siteaudit.Catalog})
	}
	p := a.painter()
	for _, sev := range []siteaudit.Severity{siteaudit.Error, siteaudit.Warning, siteaudit.Notice} {
		a.printf("%s\n", p.Bold(map[siteaudit.Severity]string{siteaudit.Error: "Errors", siteaudit.Warning: "Warnings", siteaudit.Notice: "Notices"}[sev]))
		for _, d := range siteaudit.Catalog {
			if d.Severity != sev {
				continue
			}
			note := d.Category
			if d.Unsupported != "" {
				note = "not checked: " + d.Unsupported
			}
			a.printf("  %-26s %s %s\n", d.ID, d.Title, p.Dim("("+note+")"))
		}
		a.printf("\n")
	}
	return nil
}
