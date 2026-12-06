package telemetry

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"time"
)

// Entry captures one CLI/MCP tool call's token efficiency.
type Entry struct {
	Timestamp      string  `json:"ts"`
	Command        string  `json:"cmd"`
	Target         string  `json:"target,omitempty"`
	ReturnedTokens int     `json:"returned_tokens"`
	BaselineTokens int     `json:"baseline_tokens"`
	SavedTokens    int     `json:"saved_tokens"`
	SavingsPct     float64 `json:"savings_pct"`
	DurationMs     int64   `json:"duration_ms"`
}

// CmdStats aggregates token metrics for a single command.
type CmdStats struct {
	Calls          int     `json:"calls"`
	ReturnedTokens int     `json:"returned_tokens"`
	BaselineTokens int     `json:"baseline_tokens"`
	SavedTokens    int     `json:"saved_tokens"`
	SavingsPct     float64 `json:"savings_pct"`
	AvgReturned    int     `json:"avg_returned"`
}

// Summary aggregates logged usage across agent turns, excluding workspace-wide
// overview commands (map/audit) from overall baseline inflation.
type Summary struct {
	LogPath             string               `json:"log_path"`
	TotalCalls          int                  `json:"total_calls"`
	TotalReturnedTokens int                  `json:"total_returned_tokens"`
	TotalBaselineTokens int                  `json:"total_baseline_tokens"`
	TotalSavedTokens    int                  `json:"total_saved_tokens"`
	OverallSavingsPct   float64              `json:"overall_savings_pct"`
	OverviewCalls       int                  `json:"overview_calls,omitempty"`
	OverviewReturned    int                  `json:"overview_returned_tokens,omitempty"`
	ByCommand           map[string]int       `json:"by_command"`
	CommandBreakdown    map[string]*CmdStats `json:"command_breakdown"`
}

func isOverviewCommand(cmd string) bool {
	return cmd == "map" || cmd == "audit" || cmd == "mcp:map" || cmd == "mcp:audit"
}

// Append writes a single JSONL telemetry record.
func Append(logPath string, e Entry) error {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	if e.Timestamp == "" {
		e.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if e.BaselineTokens > 0 {
		e.SavedTokens = e.BaselineTokens - e.ReturnedTokens
		if e.SavedTokens < 0 {
			e.SavedTokens = 0
		}
		e.SavingsPct = math.Round(float64(e.SavedTokens)*1000/float64(e.BaselineTokens)) / 10
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// Summarize aggregates all entries in logPath with honest per-command metrics.
func Summarize(logPath string) (*Summary, error) {
	sum := &Summary{
		LogPath:          logPath,
		ByCommand:        map[string]int{},
		CommandBreakdown: map[string]*CmdStats{},
	}
	f, err := os.Open(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return sum, nil
		}
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			continue
		}
		sum.TotalCalls++
		sum.ByCommand[e.Command]++

		cs, ok := sum.CommandBreakdown[e.Command]
		if !ok {
			cs = &CmdStats{}
			sum.CommandBreakdown[e.Command] = cs
		}
		cs.Calls++
		cs.ReturnedTokens += e.ReturnedTokens

		if isOverviewCommand(e.Command) {
			sum.OverviewCalls++
			sum.OverviewReturned += e.ReturnedTokens
			continue
		}

		cs.BaselineTokens += e.BaselineTokens
		saved := e.BaselineTokens - e.ReturnedTokens
		if saved < 0 {
			saved = 0
		}
		cs.SavedTokens += saved

		sum.TotalReturnedTokens += e.ReturnedTokens
		sum.TotalBaselineTokens += e.BaselineTokens
		sum.TotalSavedTokens += saved
	}
	for _, cs := range sum.CommandBreakdown {
		if cs.Calls > 0 {
			cs.AvgReturned = cs.ReturnedTokens / cs.Calls
		}
		if cs.BaselineTokens > 0 {
			cs.SavingsPct = math.Round(float64(cs.SavedTokens)*1000/float64(cs.BaselineTokens)) / 10
		}
	}
	if sum.TotalBaselineTokens > 0 {
		sum.OverallSavingsPct = math.Round(float64(sum.TotalSavedTokens)*1000/float64(sum.TotalBaselineTokens)) / 10
	}
	return sum, sc.Err()
}
