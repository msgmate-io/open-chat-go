package obs

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// reportEnvelope mirrors the JSON envelope of the admin endpoint
// (`GET /api/v1/admin/ticket-efficiency`), which wraps the report in window
// metadata next to the report itself.
type reportEnvelope struct {
	GeneratedAt string                  `json:"generated_at"`
	WindowHours int                     `json:"window_hours"`
	Report      *TicketEfficiencyReport `json:"Report"`
}

// ParseReport decodes a dev-loop efficiency report (ci#1366) from raw JSON. The
// admin endpoint's envelope and a bare report are both accepted, so a loop
// controller can feed the HTTP body in unchanged while a cached artifact (or a
// test) can pass the inner object. An empty, non-JSON or array body is an error
// rather than an empty report, so a controller never mistakes a failed fetch
// (502 HTML, truncated body) for "no ticket is over budget".
func ParseReport(data []byte) (TicketEfficiencyReport, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return TicketEfficiencyReport{}, fmt.Errorf("empty ticket efficiency report")
	}
	if trimmed[0] == '[' {
		return TicketEfficiencyReport{}, fmt.Errorf("unexpected JSON array: expected a ticket efficiency report object")
	}

	var envelope reportEnvelope
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return TicketEfficiencyReport{}, fmt.Errorf("decode ticket efficiency report: %w", err)
	}
	if envelope.Report != nil {
		return *envelope.Report, nil
	}

	var report TicketEfficiencyReport
	if err := json.Unmarshal(trimmed, &report); err != nil {
		return TicketEfficiencyReport{}, fmt.Errorf("decode ticket efficiency report: %w", err)
	}
	return report, nil
}

// BlockedTickets lists the tickets the loop controller must not retry, in report
// order. It is the "report over-budget tickets" side of the ci#1366 budget
// signal: an empty slice means every ticket still has budget left.
func (r TicketEfficiencyReport) BlockedTickets() []TicketEfficiency {
	blocked := make([]TicketEfficiency, 0, len(r.OverBudget))
	for _, eff := range r.OverBudget {
		if eff.OverBudget {
			blocked = append(blocked, eff)
		}
	}
	return blocked
}
