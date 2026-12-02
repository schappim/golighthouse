package agentready

import (
	"fmt"
	"math"
	"strings"
)

// LevelNames are the readiness levels, 0 to 5.
var LevelNames = []string{"Not Ready", "Basic Web Presence", "Bot-Aware", "Agent-Readable", "Agent-Integrated", "Agent-Native"}

var integrationChecks = []string{"mcpServerCard", "a2aAgentCard", "agentSkills", "apiCatalog"}

// score fills in the category scores, the overall percentage and the level.
//
// The percentage is passed/(passed+failed) over the scored checks outside
// Commerce. Neutral and unableToCheck results count neither way. Commerce
// has its own percentage and never moves the overall one.
func score(rep *Report) {
	passed, total := 0, 0
	for _, cat := range Categories {
		cs := CategoryScore{ID: cat.ID, Title: cat.Title, Optional: cat.ID == CatCommerce}
		for _, res := range rep.ordered {
			if res.Category != cat.ID || !res.Scored {
				continue
			}
			switch res.Status {
			case Pass:
				cs.Passed++
				cs.Total++
			case Fail:
				cs.Total++
			}
		}
		if cs.Total > 0 {
			pct := int(math.Round(100 * float64(cs.Passed) / float64(cs.Total)))
			cs.Score = &pct
		}
		if !cs.Optional {
			passed += cs.Passed
			total += cs.Total
		}
		rep.Categories = append(rep.Categories, cs)
	}
	if total > 0 {
		rep.Score = int(math.Round(100 * float64(passed) / float64(total)))
	}
	rep.Level, rep.NextLevel = level(rep)
	rep.LevelName = LevelNames[rep.Level]
}

// level works out the readiness level and what the next one needs.
func level(rep *Report) (int, *NextLevel) {
	name := func(id string) string {
		if c := FindCheck(id); c != nil {
			return c.Name
		}
		return id
	}
	missing := func(ids ...string) []string {
		var out []string
		for _, id := range ids {
			if !rep.passed(id) {
				out = append(out, name(id))
			}
		}
		return out
	}
	next := func(lvl int, reqs ...string) (int, *NextLevel) {
		return lvl - 1, &NextLevel{Level: lvl, Name: LevelNames[lvl], Requirements: reqs}
	}

	basics := []string{"robotsTxt", "sitemap", "linkHeaders"}
	if m := missing(basics...); len(m) > 1 {
		return next(1, fmt.Sprintf("Pass %d more of: %s", len(m)-1, strings.Join(m, ", ")))
	}
	if m := missing("robotsTxtAiRules", "contentSignals"); len(m) > 0 {
		return next(2, "Pass: "+strings.Join(m, ", "))
	}
	if !rep.passed("markdownNegotiation") {
		return next(3, "Pass: "+name("markdownNegotiation"))
	}
	missingInt := missing(integrationChecks...)
	if len(missingInt) == len(integrationChecks) {
		return next(4, "Pass at least one of: "+strings.Join(missingInt, ", "))
	}
	// Level 5 needs two of: Web Bot Auth, every integration, auth metadata.
	have := 0
	var options []string
	if rep.passed("webBotAuth") {
		have++
	} else {
		options = append(options, name("webBotAuth"))
	}
	if len(missingInt) == 0 {
		have++
	} else {
		options = append(options, "all integrations (missing: "+strings.Join(missingInt, ", ")+")")
	}
	if rep.passed("oauthDiscovery") || rep.passed("oauthProtectedResource") || rep.passed("authMd") {
		have++
	} else {
		options = append(options, "auth metadata (OAuth discovery, OAuth Protected Resource or Auth.md)")
	}
	if have < 2 {
		return next(5, fmt.Sprintf("Pass %d more of: %s", 2-have, strings.Join(options, "; ")))
	}
	return 5, nil
}

// Failing returns the checks worth fixing: failed, and either scored or
// (when includeOptional) optional.
func (r *Report) Failing(includeOptional bool) []*Result {
	var out []*Result
	for _, res := range r.ordered {
		if res.Status != Fail {
			continue
		}
		if res.Scored || includeOptional {
			out = append(out, res)
		}
	}
	return out
}

// FixPrompt renders the failing checks as instructions for a coding agent.
func (r *Report) FixPrompt(includeOptional bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Agent readiness fixes for %s\n\n", r.URL)
	fmt.Fprintf(&b, "Score: %d/100. Level %d of 5 (%s).\n\n", r.Score, r.Level, r.LevelName)
	failing := r.Failing(includeOptional)
	if len(failing) == 0 {
		if r.Level == 5 {
			b.WriteString("All scored checks passed.\n")
		} else {
			b.WriteString("No scored check is failing.\n")
		}
	}
	if r.NextLevel != nil {
		fmt.Fprintf(&b, "To reach level %d (%s): %s\n\n", r.NextLevel.Level, r.NextLevel.Name, strings.Join(r.NextLevel.Requirements, "; "))
	}
	for _, res := range failing {
		fmt.Fprintf(&b, "## %s\n\n", res.Name)
		fmt.Fprintf(&b, "- Problem: %s\n", res.Message)
		for _, ev := range res.Evidence {
			if ev.Finding.Outcome == negative && ev.Action != "conclude" && ev.Finding.Summary != "" {
				fmt.Fprintf(&b, "- Evidence: %s\n", ev.Finding.Summary)
			}
		}
		fmt.Fprintf(&b, "- Fix: %s\n", res.Fix)
		if res.Spec != "" {
			fmt.Fprintf(&b, "- Reference: %s\n", res.Spec)
		}
		fmt.Fprintf(&b, "- Verify: `golighthouse agent %s --only %s`\n\n", r.URL, res.ID)
	}
	return b.String()
}
