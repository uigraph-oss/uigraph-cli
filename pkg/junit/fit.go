package junit

import (
	"encoding/json"
	"fmt"
	"sort"
	"unicode/utf8"
)

const maxMessageBytes = 1000

// outputLimits are how much of a failed test's output is kept, tried in turn until all fits.
var outputLimits = []int{8000, 2000, 500}

// Fit makes the results small enough to send: at most maxResults of them, and maxBytes as JSON.
// Long output is shortened first. If that is not enough, passed tests are left out, then skipped
// ones, and failures last. It returns how many were left out. The counts stay as they were.
func (r *Report) Fit(maxResults, maxBytes int) int {
	total := len(r.Results)
	// Failures first, and otherwise in the order they came.
	sort.SliceStable(r.Results, func(i, j int) bool {
		return rank(r.Results[i].Status) < rank(r.Results[j].Status)
	})
	var kept []Result
	for _, limit := range outputLimits {
		var size int
		kept, size = kept[:0], len("[]")
		for _, res := range r.Results {
			res.Suite = shorten(res.Suite, maxMessageBytes)
			res.Name = shorten(res.Name, maxMessageBytes)
			res.Message = shorten(res.Message, maxMessageBytes)
			res.Output = shorten(res.Output, limit)
			raw, err := json.Marshal(res)
			if err != nil || len(kept) == maxResults || size+len(raw)+1 > maxBytes {
				break
			}
			size += len(raw) + 1
			kept = append(kept, res)
		}
		if len(kept) == total || len(kept) == maxResults {
			break
		}
	}
	r.Results = kept
	return total - len(kept)
}

func rank(status string) int {
	switch status {
	case StatusFailed, StatusError:
		return 0
	case StatusSkipped:
		return 1
	}
	return 2
}

// shorten keeps the start, where the assertion usually is, and the end, where the error usually is.
func shorten(s string, max int) string {
	if len(s) <= max {
		return s
	}
	head, tail := max*2/3, len(s)-max/3
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	for tail < len(s) && !utf8.RuneStart(s[tail]) {
		tail++
	}
	return fmt.Sprintf("%s\n… %d bytes left out …\n%s", s[:head], tail-head, s[tail:])
}
