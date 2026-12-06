// Package cli implements golighthouse's command-line interface.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"golighthouse/internal/httpx"
	"golighthouse/internal/report"
	"golighthouse/internal/toolchain"
)

// Exit codes.
const (
	exitOK        = 0
	exitError     = 1 // something went wrong
	exitUsage     = 2 // bad flags or arguments
	exitThreshold = 3 // the run worked, but the site is below a threshold
)

// app carries global flags shared by every command.
type app struct {
	version   string
	promptOut bool // print the fix list instead of the summary
	jsonOut   bool
	quiet     bool
	noColor   bool
	userAgent string
	timeout   time.Duration
	home      string

	out    io.Writer
	errOut io.Writer
}

// Execute runs the CLI and returns the process exit code.
func Execute(version string) int {
	a := &app{version: version, out: os.Stdout, errOut: os.Stderr}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := a.rootCmd().ExecuteContext(ctx)
	if err == nil {
		return exitOK
	}
	var te thresholdError
	if errors.As(err, &te) {
		if !a.jsonOut {
			fmt.Fprintln(a.errOut, "golighthouse: "+te.Error())
		}
		return exitThreshold
	}
	a.reportError(err)
	var ue usageError
	if errors.As(err, &ue) {
		return exitUsage
	}
	return exitError
}

type usageError struct{ error }

func usageErrorf(format string, args ...any) error {
	return usageError{fmt.Errorf(format, args...)}
}

// thresholdError means the scan ran but the site did not meet a threshold.
type thresholdError struct{ error }

func (a *app) reportError(err error) {
	if a.jsonOut {
		_ = json.NewEncoder(a.out).Encode(map[string]string{"error": err.Error()})
		return
	}
	fmt.Fprintln(a.errOut, "golighthouse: "+err.Error())
}

func (a *app) rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "golighthouse",
		Short: "Run Lighthouse, a site audit, and AI agent- and quantum-readiness checks across a website",
		Long: `golighthouse audits a whole website from the command line:

  - Lighthouse (performance, accessibility, best practices, SEO) on every
    page it finds in the sitemap or by following links
  - a technical SEO audit of every page (titles, canonicals, hreflang,
    duplicate content, broken links, redirects, sitemap, HTTPS...),
    reported as errors, warnings and notices
  - the agent-readiness checks of Cloudflare's "Is Your Site Agent-Ready?"
    scanner: robots.txt, sitemap, Link headers, DNS-AID, Markdown
    negotiation, AI bot rules, Content Signals, Web Bot Auth, API catalog,
    OAuth, Auth.md, MCP, A2A, Agent Skills, WebMCP, ARD, Poppy, x402, MPP,
    UCP and ACP
  - with --quantum (or golighthouse quantum), the post-quantum readiness
    checks of isitquantumready.com: hybrid ML-KEM key exchange, TLS
    versions, P-256 CA keys in the certificate chain, DNSSEC, and the
    third-party hosts and subdomains visitors also connect to

It is one binary. The first run that needs Lighthouse downloads Node.js,
Lighthouse and (if the machine has none) Chrome into its own cache; nothing
else has to be installed. The agent checks need no downloads at all.

Every command accepts --json for machine-readable output. Exit codes:
0 success, 1 error, 2 bad usage, 3 the site is below a --min-* threshold.`,
		Version:       a.version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Example: `  golighthouse scan example.com                    # everything, every page
  golighthouse agent example.com                   # agent readiness only (fast)
  golighthouse agent example.com --prompt          # fix instructions for a coding agent
  golighthouse quantum example.com                 # post-quantum TLS readiness (fast)
  golighthouse lighthouse example.com --max-pages 20 --min-score performance=80
  golighthouse pages example.com                   # which pages would be audited`,
	}
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error { return usageError{err} })
	pf := root.PersistentFlags()
	pf.BoolVar(&a.jsonOut, "json", false, "print machine-readable JSON on stdout")
	pf.BoolVarP(&a.quiet, "quiet", "q", false, "no progress output on stderr")
	pf.BoolVar(&a.noColor, "no-color", false, "disable colour (also off when NO_COLOR is set or output is not a terminal)")
	pf.StringVar(&a.userAgent, "user-agent", "", "User-Agent for golighthouse's own HTTP requests")
	pf.DurationVar(&a.timeout, "timeout", 20*time.Second, "timeout for each HTTP request")
	pf.StringVar(&a.home, "home", "", "cache directory for Node.js, Lighthouse and Chrome (default: $GOLIGHTHOUSE_HOME or the user cache dir)")

	root.AddCommand(
		a.scanCmd(),
		a.agentCmd(),
		a.lighthouseCmd(),
		a.auditCmd(),
		a.quantumCmd(),
		a.pagesCmd(),
		a.checksCmd(),
		a.setupCmd(),
		a.doctorCmd(),
		a.mcpCmd(),
	)
	return root
}

func (a *app) client() *httpx.Client {
	ua := a.userAgent
	if ua == "" {
		ua = "golighthouse/" + a.version + " (+https://github.com/schappim/golighthouse)"
	}
	return httpx.New(ua, a.timeout)
}

func (a *app) painter() report.Painter {
	color := !a.noColor && os.Getenv("NO_COLOR") == "" && !a.jsonOut
	if f, ok := a.out.(*os.File); !ok || !term.IsTerminal(int(f.Fd())) {
		color = false
	}
	return report.Painter{Color: color}
}

// progressf writes a progress line to stderr unless --quiet.
func (a *app) progressf(format string, args ...any) {
	if a.quiet {
		return
	}
	fmt.Fprintf(a.errOut, format+"\n", args...)
}

func (a *app) printf(format string, args ...any) { fmt.Fprintf(a.out, format, args...) }

func (a *app) printJSON(v any) error {
	enc := json.NewEncoder(a.out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func (a *app) toolOptions() toolchain.Options {
	return toolchain.Options{Home: a.home, Log: a.progressf}
}

func exactArgs(n int, what string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != n {
			return usageErrorf("%s needs %s (see: golighthouse %s --help)", cmd.Name(), what, cmd.Name())
		}
		return nil
	}
}

func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return usageErrorf("%s takes no arguments", cmd.Name())
	}
	return nil
}
