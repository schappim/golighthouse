package cli

import (
	"context"
	"fmt"
	"net/url"

	"github.com/spf13/cobra"

	"golighthouse/internal/agentready"
	"golighthouse/internal/quantum"
	"golighthouse/internal/report"
)

// quantumFlags tune the post-quantum readiness checks. On scan and audit
// they are an option (--quantum); the quantum command always runs them.
type quantumFlags struct {
	enabled       bool
	noPartners    bool
	maxPartners   int
	subdomains    bool
	maxSubdomains int
	minScore      int
}

// add registers the flags of the quantum command.
func (f *quantumFlags) add(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.BoolVar(&f.noPartners, "no-partners", false, "do not check the third-party hosts the page loads from")
	fl.IntVar(&f.maxPartners, "max-partners", quantum.MaxPartnerHosts, "check at most this many third-party hosts")
	fl.BoolVar(&f.subdomains, "subdomains", false, "also check the subdomains listed in certificate transparency logs (asks certspotter.com, else crt.sh)")
	fl.IntVar(&f.maxSubdomains, "max-subdomains", quantum.MaxEstateHosts, "with --subdomains, check at most this many hostnames")
	fl.IntVar(&f.minScore, "min-score", 0, "exit with code 3 when the quantum-readiness score is below this (0-100)")
}

// addOption registers the flags that make the checks an option of scan and
// audit. Third-party hosts are checked unless --no-external is given.
func (f *quantumFlags) addOption(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.BoolVar(&f.enabled, "quantum", false, "also run the post-quantum readiness checks (TLS key exchange, certificate chain, third-party hosts)")
	fl.BoolVar(&f.subdomains, "quantum-subdomains", false, "with --quantum, also check the subdomains listed in certificate transparency logs")
	fl.IntVar(&f.minScore, "min-quantum", 0, "exit with code 3 when the quantum-readiness score is below this (0-100); implies --quantum")
	f.maxPartners, f.maxSubdomains = quantum.MaxPartnerHosts, quantum.MaxEstateHosts
}

func (f *quantumFlags) validate() error {
	if f.minScore < 0 || f.minScore > 100 {
		return usageErrorf("the minimum quantum-readiness score must be between 0 and 100")
	}
	if f.maxPartners < 1 || f.maxPartners > 200 {
		return usageErrorf("--max-partners must be between 1 and 200")
	}
	if f.maxSubdomains < 1 || f.maxSubdomains > 500 {
		return usageErrorf("--max-subdomains must be between 1 and 500")
	}
	if f.minScore > 0 || f.subdomains {
		f.enabled = true
	}
	return nil
}

func (a *app) runQuantum(ctx context.Context, target *url.URL, f *quantumFlags) *quantum.Report {
	return quantum.Run(ctx, target, quantum.Options{
		UserAgent:     a.userAgentString(),
		Timeout:       a.timeout,
		Partners:      !f.noPartners,
		MaxPartners:   f.maxPartners,
		Subdomains:    f.subdomains,
		MaxSubdomains: f.maxSubdomains,
		Log:           a.progressf,
	})
}

func quantumFailures(rep *quantum.Report, f *quantumFlags) []string {
	if f.minScore > 0 && rep.Score < f.minScore {
		if !rep.Reachable {
			return []string{fmt.Sprintf("the quantum-readiness checks could not reach %s (%s)", rep.Address(), rep.Error)}
		}
		return []string{fmt.Sprintf("quantum-readiness score %d is below %d", rep.Score, f.minScore)}
	}
	return nil
}

func (a *app) quantumCmd() *cobra.Command {
	var qf quantumFlags
	var outDir string
	var open, verbose bool
	cmd := &cobra.Command{
		Use:     "quantum URL",
		Aliases: []string{"pq", "quantum-ready"},
		Short:   "Check how ready a site's HTTPS is for post-quantum cryptography",
		Long: `quantum checks the TLS endpoint of a site the way isitquantumready.com does,
from your own machine:

  Key exchange      TLS 1.3; hybrid ML-KEM groups (X25519MLKEM768,
                    SecP256r1MLKEM768, SecP384r1MLKEM1024) each tried on
                    their own; whether a browser-style handshake gets one
  Protocol hygiene  TLS 1.0 and 1.1 off; the TLS 1.2 fallback; the cipher
  Authentication    P-256 CA keys in the certificate chain (Chrome will
                    reject them from 15 March 2027); the server key; DNSSEC

The score (0-100) counts TLS 1.3 (15), hybrid key exchange (35), browsers
getting it (20), legacy TLS off (10) and the certificate chain (20).

It then fetches the page once and makes one handshake to each third-party
host it loads scripts, frames, styles, fonts, images or media from or
preconnects to, since visitors connect to those too (--no-partners leaves
them out). With --subdomains it also checks the hostnames certificate
transparency logs list under the domain. Each probe is a bare TLS handshake:
no HTTP request is sent on it. DNSSEC is looked up over DNS-over-HTTPS at
Cloudflare, only for names that resolve to public addresses.

It needs no downloads. A port in an https URL is probed instead of 443.`,
		Example: `  golighthouse quantum example.com
  golighthouse quantum example.com -v                 # the detail behind every check
  golighthouse quantum example.com --prompt           # fix list for a coding agent
  golighthouse quantum example.com --subdomains       # the whole estate
  golighthouse quantum https://staging.internal:8443 --no-partners
  golighthouse quantum example.com --min-score 100    # for CI
  golighthouse scan example.com --quantum             # as part of a full scan`,
		Args: exactArgs(1, "a URL"),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := agentready.NormalizeURL(args[0])
			if err != nil {
				return usageError{err}
			}
			if err := qf.validate(); err != nil {
				return err
			}
			ctx := cmd.Context()
			site := a.newSite(target.String())
			site.Quantum = a.runQuantum(ctx, target, &qf)
			site.Failures = append(site.Failures, quantumFailures(site.Quantum, &qf)...)
			if ctx.Err() != nil {
				site.Failures = append(site.Failures, "the run was interrupted; results are partial")
			}
			return a.finish(site, outDir, open, func() {
				if a.promptOut {
					a.printf("%s", report.Fixes(site))
					return
				}
				report.QuantumText(a.out, site.Quantum, a.painter(), verbose)
			})
		},
	}
	qf.add(cmd)
	fl := cmd.Flags()
	fl.BoolVarP(&verbose, "verbose", "v", false, "show the detail behind every check and every host checked")
	fl.StringVarP(&outDir, "output", "o", "", "also write report.html, report.md, fixes.md and summary.json to this directory")
	fl.BoolVar(&open, "open", false, "with --output, open the HTML report when done")
	fl.BoolVar(&a.promptOut, "prompt", false, "print the fix list (every failing check with server-specific fixes) as Markdown, to give to a coding agent")
	return cmd
}

// quantumCatalog prints every quantum-readiness check.
func (a *app) quantumCatalog() error {
	if a.jsonOut {
		return a.printJSON(map[string]any{"checks": quantum.Catalog, "levels": quantum.LevelNames, "rulesVersion": quantum.RulesVersion})
	}
	p := a.painter()
	for _, cat := range quantum.Categories {
		a.printf("%s\n", p.Bold(cat))
		for _, c := range quantum.Catalog {
			if c.Category != cat {
				continue
			}
			kind := fmt.Sprintf("%d points", c.MaxPoints)
			if c.MaxPoints == 0 {
				kind = "not scored"
			}
			a.printf("  %-18s %s %s\n", c.ID, c.Summary, p.Dim("("+kind+")"))
		}
		a.printf("\n")
	}
	a.printf("%s\n", p.Bold("Readiness levels"))
	for _, l := range []string{quantum.LevelReady, quantum.LevelPartial, quantum.LevelNotReady, quantum.LevelUnreachable} {
		a.printf("  %-12s %s\n", l, quantum.LevelNames[l])
	}
	return nil
}
