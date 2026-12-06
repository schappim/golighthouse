package lighthouse

import (
	"encoding/json"
	"math"
	"strings"

	"golighthouse/internal/agentready"
)

// Lighthouse's robots-txt audit fails a robots.txt that has any directive
// outside its own short list, and that costs the SEO score. The agent
// directives golighthouse's agent-readiness checks recommend
// (Content-Signal, Agentmap) are such directives. Crawlers ignore lines they
// do not know, so having them is not an SEO problem, and a site should not
// have to choose between the two scores.
//
// AcceptAgentDirectives counts the audit as passed when agent directives are
// its only complaint, recomputes the category score from Lighthouse's own
// weights, and records both scores in Adjustments. Real robots.txt errors,
// such as a malformed line or a rule outside any group, still fail.

const robotsAuditID = "robots-txt"

// Adjustment is a category score golighthouse changed, and why.
type Adjustment struct {
	Category string `json:"category"`
	Audit    string `json:"audit"`
	// Lighthouse is the score Lighthouse (and PageSpeed Insights) gives;
	// Score the one golighthouse reports.
	Lighthouse int    `json:"lighthouse"`
	Score      int    `json:"score"`
	Reason     string `json:"reason"`
}

type robotsDetails struct {
	Details struct {
		Items []struct {
			Line    string `json:"line"`
			Message string `json:"message"`
		} `json:"items"`
	} `json:"details"`
}

// agentDirectivesOnly reports which agent directives the robots-txt audit
// flagged, and whether they are its only complaint.
func agentDirectivesOnly(raw json.RawMessage) ([]string, bool) {
	var d robotsDetails
	if json.Unmarshal(raw, &d) != nil || len(d.Details.Items) == 0 {
		return nil, false
	}
	var names []string
	seen := map[string]bool{}
	for _, it := range d.Details.Items {
		if it.Message != "Unknown directive" {
			return nil, false
		}
		name, _, ok := strings.Cut(it.Line, ":")
		name = strings.ToLower(strings.TrimSpace(name))
		if !ok || !agentready.IsAgentRobotsDirective(name) {
			return nil, false
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, strings.TrimSpace(strings.SplitN(it.Line, ":", 2)[0]))
		}
	}
	return names, true
}

// AcceptAgentDirectives adjusts a parsed page as described above. raw is
// the Lighthouse JSON report the page was parsed from.
func AcceptAgentDirectives(raw []byte, page *Page) {
	var r struct {
		Categories map[string]struct {
			Score     *float64 `json:"score"`
			AuditRefs []struct {
				ID     string  `json:"id"`
				Weight float64 `json:"weight"`
			} `json:"auditRefs"`
		} `json:"categories"`
		Audits map[string]json.RawMessage `json:"audits"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return
	}
	robots, ok := r.Audits[robotsAuditID]
	if !ok {
		return
	}
	var ra struct {
		Score *float64 `json:"score"`
	}
	if json.Unmarshal(robots, &ra) != nil || ra.Score == nil || *ra.Score >= 1 {
		return
	}
	names, ok := agentDirectivesOnly(robots)
	if !ok {
		return
	}
	scoreOf := func(id string) (float64, bool) {
		var a struct {
			Score            *float64 `json:"score"`
			ScoreDisplayMode string   `json:"scoreDisplayMode"`
		}
		if json.Unmarshal(r.Audits[id], &a) != nil || a.Score == nil {
			return 0, false
		}
		switch a.ScoreDisplayMode {
		case "informative", "notApplicable", "manual", "error":
			return 0, false
		}
		return *a.Score, true
	}
	changed := false
	for cat, c := range r.Categories {
		if c.Score == nil {
			continue
		}
		var sum, weights, sumAccepted float64
		counts := false
		for _, ref := range c.AuditRefs {
			s, ok := scoreOf(ref.ID)
			if !ok || ref.Weight == 0 {
				continue
			}
			weights += ref.Weight
			sum += ref.Weight * s
			if ref.ID == robotsAuditID {
				counts = true
				s = 1
			}
			sumAccepted += ref.Weight * s
		}
		if !counts || weights == 0 {
			continue
		}
		// Only adjust when the weighted mean reproduces Lighthouse's own
		// score, so a change in Lighthouse's scoring is never misreported.
		lighthouseScore := int(math.Round(*c.Score * 100))
		if int(math.Round(sum/weights*100)) != lighthouseScore {
			continue
		}
		score := int(math.Round(sumAccepted / weights * 100))
		if score == lighthouseScore {
			continue
		}
		page.Scores[cat] = score
		page.Adjustments = append(page.Adjustments, Adjustment{
			Category: cat, Audit: robotsAuditID, Lighthouse: lighthouseScore, Score: score,
			Reason: "Lighthouse's only complaint about robots.txt is " + directiveList(names) +
				", which crawlers ignore and golighthouse's agent-readiness checks recommend",
		})
		changed = true
	}
	if !changed {
		return
	}
	kept := page.Failed[:0]
	for _, a := range page.Failed {
		if a.ID != robotsAuditID {
			kept = append(kept, a)
		}
	}
	page.Failed = kept
}

func directiveList(names []string) string {
	if len(names) == 1 {
		return "the agent directive " + names[0]
	}
	return "the agent directives " + strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
