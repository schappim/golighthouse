package report

import (
	"fmt"
	"io"
	"strings"

	"golighthouse/internal/quantum"
)

// quantumMark is the symbol and word for a quantum check status.
func (p Painter) quantumMark(st quantum.Status) string {
	switch st {
	case quantum.Pass:
		return p.Green("✓ pass")
	case quantum.Fail:
		return p.Red("✗ fail")
	case quantum.Warn:
		return p.Yellow("! warn")
	case quantum.Future:
		return p.Dim("~ later")
	}
	return p.Dim("- info")
}

func quantumLevelClass(level string) string {
	switch level {
	case quantum.LevelReady:
		return "good"
	case quantum.LevelPartial:
		return "mid"
	}
	return "bad"
}

// QuantumText prints a quantum-readiness report.
func QuantumText(w io.Writer, rep *quantum.Report, p Painter, verbose bool) {
	fmt.Fprintf(w, "%s  %s\n", p.Bold("Quantum readiness"), rep.Address())
	if !rep.Reachable {
		fmt.Fprintf(w, "%s\n", p.Red(rep.Summary))
		quantumHostsText(w, rep, p, verbose)
		return
	}
	headline := rep.Headline
	switch quantumLevelClass(rep.Level) {
	case "good":
		headline = p.Green(headline)
	case "mid":
		headline = p.Yellow(headline)
	default:
		headline = p.Red(headline)
	}
	fmt.Fprintf(w, "Score %s/100   %s: %s\n", p.Bold(strings.TrimSpace(p.Score(rep.Score))), p.Bold(headline), rep.Summary)
	if c := rep.Connection; c != nil {
		note := ""
		if !c.Browser {
			note = "; the browser-style handshake failed, so this is a classical-only one"
		}
		fmt.Fprintf(w, "%s\n", p.Dim(fmt.Sprintf("Connection: %s, %s key exchange, %s (%s%s)", c.Version, c.Group, c.Cipher, rep.IP, note)))
	}
	for _, cat := range quantum.Categories {
		first := true
		for _, c := range rep.Checks {
			if c.Category != cat {
				continue
			}
			if first {
				fmt.Fprintf(w, "\n%s\n", p.Bold(cat))
				first = false
			}
			tag := ""
			if !c.Scored() {
				tag = p.Dim(" (not scored)")
			}
			fmt.Fprintf(w, "  %s  %-40s %s%s\n", p.quantumMark(c.Status), truncate(c.Title, 40), c.Summary, tag)
			if verbose && c.Detail != "" {
				fmt.Fprintf(w, "            %s\n", p.Dim(c.Detail))
			}
			if c.Fix != "" && (c.Status == quantum.Fail || verbose) {
				fix := c.Fix
				if !verbose {
					fix = strings.SplitN(c.FixGuide.Intro, "\n", 2)[0]
				}
				fmt.Fprintf(w, "            %s %s\n", p.Yellow("fix:"), strings.ReplaceAll(fix, "\n", "\n                 "))
			}
		}
	}
	if verbose {
		if cert := rep.Certificate; cert != nil && len(cert.Chain) > 0 {
			fmt.Fprintf(w, "\n%s\n", p.Bold("Certificate chain"))
			for _, cc := range cert.Chain {
				key := cc.PublicKey
				if cc.P256 && cc.Role != "server" {
					key = p.Red(key)
				}
				fmt.Fprintf(w, "  %-12s %s  %s\n", cc.Role, cc.Subject, key)
			}
		}
	}
	quantumHostsText(w, rep, p, verbose)
}

// quantumHostsText prints the third-party hosts and subdomains surveyed.
func quantumHostsText(w io.Writer, rep *quantum.Report, p Painter, verbose bool) {
	if s := rep.Partners; s != nil {
		fmt.Fprintf(w, "\n%s", p.Bold("Third-party hosts"))
		switch {
		case s.Error != "":
			fmt.Fprintf(w, "  %s\n", p.Dim("not checked: "+s.Error))
		case s.Total == 0:
			fmt.Fprintf(w, "  %s\n", p.Dim("none: the page loads nothing from other organisations' hosts"))
		default:
			fmt.Fprintf(w, "  %s\n", quantumHostsLine(s.Total, len(s.Hosts), s.Findings))
			for _, h := range s.Hosts {
				quantumHostText(w, p, h.QuickResult, strings.Join(h.Kinds, ", "), verbose)
			}
		}
	}
	if e := rep.Subdomains; e != nil {
		fmt.Fprintf(w, "\n%s", p.Bold("Subdomains of "+e.Domain))
		if e.Error != "" {
			fmt.Fprintf(w, "  %s\n", p.Dim("not checked: "+e.Error))
		} else {
			findings := 0
			for _, h := range e.Hosts {
				if h.Finding() {
					findings++
				}
			}
			fmt.Fprintf(w, "  %s\n", quantumHostsLine(e.Total, len(e.Hosts), findings))
			for _, h := range e.Hosts {
				quantumHostText(w, p, h, "", verbose)
			}
			if e.Incomplete {
				fmt.Fprintf(w, "  %s\n", p.Dim("The survey ran out of time before every host was tried."))
			}
		}
	}
}

func quantumHostsLine(total, checked, findings int) string {
	s := plural(total, "found", "found")
	if checked < total {
		s += fmt.Sprintf(", %d checked", checked)
	}
	if findings > 0 {
		return s + ", " + plural(findings, "to raise", "to raise")
	}
	return s
}

// quantumHostText prints one host of a quick survey: problems always, the
// rest only when verbose.
func quantumHostText(w io.Writer, p Painter, h quantum.QuickResult, kinds string, verbose bool) {
	name := h.Host
	if kinds != "" {
		name += p.Dim(" (" + kinds + ")")
	}
	switch {
	case h.Finding():
		var why []string
		if !h.PostQuantum {
			why = append(why, "classical key exchange only ("+h.Group+")")
		}
		if h.P256Chain {
			why = append(why, "P-256 CA key in the chain ("+h.P256CA+")")
		}
		fmt.Fprintf(w, "  %s %s  %s\n", p.Red("✗"), name, strings.Join(why, "; "))
	case !verbose:
	case h.Reachable:
		fmt.Fprintf(w, "  %s %s  %s\n", p.Green("✓"), name, h.Group)
	default:
		fmt.Fprintf(w, "  %s %s  %s\n", p.Dim("-"), name, p.Dim("no answer: "+h.Error))
	}
}

func quantumStatusWord(st quantum.Status) string {
	switch st {
	case quantum.Pass:
		return "pass"
	case quantum.Fail:
		return "FAIL"
	case quantum.Warn:
		return "warning"
	case quantum.Future:
		return "not yet possible"
	}
	return "info"
}

// quantumMarkdown writes the quantum section of report.md.
func quantumMarkdown(b *strings.Builder, rep *quantum.Report) {
	fmt.Fprintf(b, "## Quantum readiness\n\n")
	if !rep.Reachable {
		fmt.Fprintf(b, "%s\n", rep.Summary)
	} else {
		fmt.Fprintf(b, "**Score %d/100. %s:** %s\n\n", rep.Score, rep.Headline, rep.Summary)
	}
	if c := rep.Connection; c != nil {
		note := ""
		if !c.Browser {
			note = " The browser-style handshake failed, so this is from a classical-only one."
		}
		fmt.Fprintf(b, "Connection: %s, %s key exchange, %s.%s\n\n", c.Version, c.Group, c.Cipher, note)
	}
	if len(rep.Checks) > 0 {
		b.WriteString("| Check | Category | Result | Points | Detail |\n|---|---|---|---|---|\n")
	}
	for _, c := range rep.Checks {
		points := "not scored"
		if c.Scored() {
			points = fmt.Sprintf("%d/%d", c.Points, c.MaxPoints)
		}
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s |\n", mdCell(c.Title), c.Category, quantumStatusWord(c.Status), points, mdCell(c.Summary))
	}
	if len(rep.KeyExchange) > 0 {
		b.WriteString("\n| Hybrid group | Accepted |\n|---|---|\n")
		for _, g := range rep.KeyExchange {
			fmt.Fprintf(b, "| %s | %s |\n", g.Name, g.Supported)
		}
	}
	if s := rep.Partners; s != nil {
		b.WriteString("\n### Third-party hosts\n\n")
		switch {
		case s.Error != "":
			fmt.Fprintf(b, "Not checked: %s.\n", s.Error)
		case s.Total == 0:
			b.WriteString("The page loads nothing from other organisations' hosts.\n")
		default:
			fmt.Fprintf(b, "%d found, %d checked, %d to raise.\n\n| Host | Loads | Key exchange | Post-quantum | P-256 CA |\n|---|---|---|---|---|\n", s.Total, len(s.Hosts), s.Findings)
			for _, h := range s.Hosts {
				fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n", h.Host, strings.Join(h.Kinds, ", "), quickGroup(h.QuickResult), yesNo(h.Reachable, h.PostQuantum), yesNo(h.Reachable, h.P256Chain))
			}
		}
	}
	if e := rep.Subdomains; e != nil {
		fmt.Fprintf(b, "\n### Subdomains of %s\n\n", e.Domain)
		if e.Error != "" {
			fmt.Fprintf(b, "Not checked: %s.\n", e.Error)
		} else {
			fmt.Fprintf(b, "%d found in certificate transparency logs, %d checked: %d answered, %d with post-quantum key exchange, %d with a P-256 CA key in the chain.\n\n| Host | Key exchange | Post-quantum | P-256 CA |\n|---|---|---|---|\n",
				e.Total, len(e.Hosts), e.Reachable, e.PostQuantum, e.P256Chain)
			for _, h := range e.Hosts {
				fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n", h.Host, quickGroup(h), yesNo(h.Reachable, h.PostQuantum), yesNo(h.Reachable, h.P256Chain))
			}
		}
	}
	b.WriteString("\n")
}

func quickGroup(h quantum.QuickResult) string {
	if !h.Reachable {
		return "no answer"
	}
	return h.Version + ", " + h.Group
}

func yesNo(known, v bool) string {
	switch {
	case !known:
		return "-"
	case v:
		return "yes"
	}
	return "no"
}
