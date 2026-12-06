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

// Summary aggregates logged usage across agent turns.
type Summary struct {
	LogPath             string         `json:"log_path"`
	TotalCalls          int            `json:"total_calls"`
	TotalReturnedTokens int            `json:"total_returned_tokens"`
	TotalBaselineTokens int            `json:"total_baseline_tokens"`
	TotalSavedTokens    int            `json:"total_saved_tokens"`
	OverallSavingsPct   float64        `json:"overall_savings_pct"`
	ByCommand           map[string]int `json:"by_command"`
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

// Summarize aggregates all entries in logPath.
func Summarize(logPath string) (*Summary, error) {
	sum := &Summary{
		LogPath:   logPath,
		ByCommand: map[string]int{},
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
		sum.TotalReturnedTokens += e.ReturnedTokens
		sum.TotalBaselineTokens += e.BaselineTokens
		sum.TotalSavedTokens += e.SavedTokens
		sum.ByCommand[e.Command]++
	}
	if sum.TotalBaselineTokens > 0 {
		sum.OverallSavingsPct = math.Round(float64(sum.TotalSavedTokens)*1000/float64(sum.TotalBaselineTokens)) / 10
	}
	return sum, sc.Err()
}
