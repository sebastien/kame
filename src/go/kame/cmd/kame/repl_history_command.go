package main

import (
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (h *replHistory) recordingStatus() string {
	switch {
	case h.disabled:
		return "disabled"
	case h.paused:
		return "off"
	default:
		return "on"
	}
}

// list prints the selected view oldest first, then the ways out of it.
func (h *replHistory) list(out io.Writer) {
	other, description := "-g", "global"
	if h.global {
		other, description = "-l", "local"
		fmt.Fprintln(out, "history: global")
	} else {
		fmt.Fprintf(out, "history: local %q\n", h.scope.Root)
	}
	fmt.Fprintln(out, "history: recording "+h.recordingStatus())
	h.writeRows(out, h.view)
	fmt.Fprintln(out)
	fmt.Fprintf(out, "  history %s  show %s history\n", other, description)
	fmt.Fprintln(out, "  history redact [--all]         find or delete possible secrets")
	fmt.Fprintln(out, "  history redact local|global ID  delete one entry")
	fmt.Fprintln(out, "  Ctrl-R      search history")
	fmt.Fprintln(out, "  Ctrl-X r    pick from history")
}

func (h *replHistory) stageRows(scope string) string {
	view := h.view
	if scope != "selected" {
		view = h.recallView(nil, scope == "global")
	}
	var out strings.Builder
	h.writeRows(&out, view)
	return out.String()
}

func (h *replHistory) writeRows(out io.Writer, view []historyEntry) {
	now := h.now()
	for _, entry := range view {
		if entry.Text != "" && h.current(entry, now) {
			fmt.Fprintf(out, "%s  %s\n", entry.ID, strconv.QuoteToGraphic(entry.Text))
		}
	}
}

func (h *replHistory) redact(scope, id string, errOut io.Writer) int {
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != 16 {
		fmt.Fprintln(errOut, "kash: history: expected a 32-digit hexadecimal entry ID")
		return 1
	}
	if h.disabled {
		fmt.Fprintln(errOut, "kash: history: disabled by configuration")
		return 1
	}
	found := false
	remove := func(e historyEntry) bool {
		match := e.ID == id && (scope == "global" || h.inLocalRecall(e))
		found = found || match
		return match
	}
	if err := h.update(nil, remove); err != nil {
		h.entries = slices.DeleteFunc(h.entries, remove)
		h.selectView()
		fmt.Fprintln(errOut, "kash: history: could not redact persistent history")
		return 1
	}
	h.selectView()
	if !found {
		fmt.Fprintln(errOut, "kash: history: entry not found in requested scope")
		return 1
	}
	return 0
}

func (h *replHistory) redactCandidates(all bool, out, errOut io.Writer) int {
	if h.disabled {
		fmt.Fprintln(errOut, "kash: history: disabled by configuration")
		return 1
	}
	count := 0
	var remove func(historyEntry) bool
	if all {
		remove = func(entry historyEntry) bool {
			if historySecretCandidate(entry.Text) == "" {
				return false
			}
			count++
			return true
		}
	}
	if err := h.update(nil, remove); err != nil {
		fmt.Fprintln(errOut, "kash: history: could not scan or redact persistent history")
		return 1
	}
	h.selectView()
	if all {
		fmt.Fprintf(out, "history: redacted %d candidate entries\n", count)
		return 0
	}
	for _, entry := range h.entries {
		if reason := historySecretCandidate(entry.Text); reason != "" {
			fmt.Fprintf(out, "%s  %s  %s\n", entry.ID, entry.Time.Local().Format(time.RFC3339), reason)
			count++
		}
	}
	fmt.Fprintf(out, "history: found %d candidate entries\n", count)
	return 0
}

func (h *replHistory) command(text string, out, errOut io.Writer) (bool, int) {
	fields := strings.Fields(text)
	if len(fields) == 0 || fields[0] != "history" || strings.ContainsAny(text, "\n;|&<>") {
		return false, 0
	}
	if len(fields) == 1 {
		h.list(out)
		return true, 0
	}
	if len(fields) == 2 {
		switch fields[1] {
		case "-l", "--local":
			h.setScope(false)
		case "-g", "--global":
			h.setScope(true)
		case "redact":
			return true, h.redactCandidates(false, out, errOut)
		case "on", "off":
			if fields[1] == "on" && h.disabled {
				fmt.Fprintln(errOut, "kash: history: disabled by configuration")
				return true, 1
			}
			h.paused = fields[1] == "off"
			fmt.Fprintln(out, "history: recording "+h.recordingStatus())
			return true, 0
		default:
			return true, historyUsage(errOut)
		}
		h.refresh(h.cwd)
		h.list(out)
		return true, 0
	}
	if len(fields) == 3 && fields[1] == "redact" && fields[2] == "--all" {
		return true, h.redactCandidates(true, out, errOut)
	}
	if len(fields) == 3 && fields[1] == "clear" && (fields[2] == "local" || fields[2] == "global") {
		if h.disabled {
			return true, 0
		}
		remove := func(e historyEntry) bool { return fields[2] == "global" || e.Scope == h.scope }
		err := h.update(nil, remove)
		if err != nil {
			h.entries = slices.DeleteFunc(h.entries, remove)
		}
		h.selectView()
		if err != nil {
			fmt.Fprintln(errOut, "kash: history: could not clear persistent history")
			return true, 1
		}
		return true, 0
	}
	if len(fields) == 4 && fields[1] == "redact" && (fields[2] == "local" || fields[2] == "global") {
		return true, h.redact(fields[2], fields[3], errOut)
	}
	return true, historyUsage(errOut)
}

func historyUsage(errOut io.Writer) int {
	fmt.Fprintln(errOut, "usage: history [-l|--local|-g|--global|on|off|clear local|global|redact [--all | local ID | global ID]]")
	return 1
}
