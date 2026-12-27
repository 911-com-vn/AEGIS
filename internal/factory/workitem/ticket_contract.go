package workitem

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/aegis/aegis/internal/factory/definition"
)

// ErrTicketContractInvalid is returned when a factory with
// x-aegis.ticketContract.mode=strict receives a work item missing required fields.
var ErrTicketContractInvalid = errors.New("ticket_contract_invalid")

// StructuredTicket holds the 4 canonical fields of a strict night-shift ticket (F16-Δ14).
type StructuredTicket struct {
	Outcome     string `json:"outcome,omitempty"`
	Constraints string `json:"constraints,omitempty"`
	Verify      string `json:"verify,omitempty"`
	Budget      string `json:"budget,omitempty"`
}

// TicketContractConfig is parsed from factory.yaml x-aegis.ticketContract.
type TicketContractConfig struct {
	Mode      string // "freeform" (default) | "strict"
	OnMissing string // "reject" (default) | "park_human"
}

// ParseTicketContract reads x-aegis.ticketContract from a definition snapshot.
func ParseTicketContract(snap definition.Snapshot) TicketContractConfig {
	cfg := TicketContractConfig{Mode: "freeform", OnMissing: "reject"}
	tree, _ := definition.Parse(snap.Files)
	if tree == nil || tree.Factory.XAegis == nil {
		return cfg
	}
	raw, ok := tree.Factory.XAegis["ticketContract"].(map[string]any)
	if !ok {
		return cfg
	}
	if mode, _ := raw["mode"].(string); mode == "strict" {
		cfg.Mode = "strict"
	}
	if onMissing, _ := raw["onMissing"].(string); onMissing == "park_human" {
		cfg.OnMissing = "park_human"
	}
	return cfg
}

var (
	reFieldLabel   = regexp.MustCompile(`(?i)^\s*(?:[-*]\s*)?(?:\*\*)?(outcome|constraints|verify|budget)(?:\*\*)?\s*:\s*(.*)$`)
	reFieldHeading = regexp.MustCompile(`(?i)^\s*#{1,4}\s*(outcome|constraints|verify|budget)\s*$`)
)

// ValidateStructuredTicket resolves the 4 required fields from an optional
// structured ticket payload and/or markdown labels/headings in body.
// Returns the resolved ticket and any missing field names in canonical order.
func ValidateStructuredTicket(body string, explicit *StructuredTicket) (StructuredTicket, []string) {
	var out StructuredTicket
	if explicit != nil {
		out.Outcome = strings.TrimSpace(explicit.Outcome)
		out.Constraints = strings.TrimSpace(explicit.Constraints)
		out.Verify = strings.TrimSpace(explicit.Verify)
		out.Budget = strings.TrimSpace(explicit.Budget)
	}

	parsed := parseTicketFieldsFromBody(body)
	if out.Outcome == "" {
		out.Outcome = parsed["outcome"]
	}
	if out.Constraints == "" {
		out.Constraints = parsed["constraints"]
	}
	if out.Verify == "" {
		out.Verify = parsed["verify"]
	}
	if out.Budget == "" {
		out.Budget = parsed["budget"]
	}

	var missing []string
	if out.Outcome == "" {
		missing = append(missing, "outcome")
	}
	if out.Constraints == "" {
		missing = append(missing, "constraints")
	}
	if out.Verify == "" {
		missing = append(missing, "verify")
	}
	if out.Budget == "" {
		missing = append(missing, "budget")
	}
	return out, missing
}

func parseTicketFieldsFromBody(body string) map[string]string {
	fields := map[string]string{}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	current := ""
	var buf []string
	flush := func() {
		if current != "" && fields[current] == "" {
			if val := strings.TrimSpace(strings.Join(buf, "\n")); val != "" {
				fields[current] = val
			}
		}
		current = ""
		buf = nil
	}
	for _, line := range lines {
		if m := reFieldLabel.FindStringSubmatch(line); len(m) == 3 {
			flush()
			key := strings.ToLower(m[1])
			val := strings.TrimSpace(m[2])
			if val != "" {
				fields[key] = val
			} else {
				current = key
			}
			continue
		}
		if m := reFieldHeading.FindStringSubmatch(line); len(m) == 2 {
			flush()
			current = strings.ToLower(m[1])
			continue
		}
		if current != "" {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				flush()
				continue
			}
			if trimmed != "" {
				buf = append(buf, trimmed)
			}
		}
	}
	flush()
	return fields
}

func formatMissingTicketQuestion(missing []string) string {
	return fmt.Sprintf(
		"This factory enforces a strict 4-field ticket contract (`outcome`, `constraints`, `verify`, `budget`). Missing required field(s): %s. Please reply with the missing field(s) to start this work item.",
		strings.Join(missing, ", "),
	)
}
