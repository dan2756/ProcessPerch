package main

import (
	"fmt"
	"math"
	"path"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Group is a set of processes that belong to the same app.
type Group struct {
	Key    string  // outermost bundle path for apps, process name otherwise
	Name   string  // display name, e.g. "Google Chrome"
	Bundle string  // outermost .app bundle path, empty for plain processes
	CPU    float64 // summed %CPU
	RSS    uint64  // summed resident memory in bytes
	Procs  []Process
}

// PIDs returns the group's process IDs in display order.
func (g *Group) PIDs() []int {
	pids := make([]int, len(g.Procs))
	for i, p := range g.Procs {
		pids[i] = p.PID
	}
	return pids
}

// groupProcesses rolls processes up by owning app. Groups come back in the
// order their first process appeared; callers sort them.
func groupProcesses(procs []Process) []Group {
	var groups []Group
	index := make(map[string]int)
	for _, p := range procs {
		key, name, bundle := classify(p.Comm)
		i, ok := index[key]
		if !ok {
			i = len(groups)
			index[key] = i
			groups = append(groups, Group{Key: key, Name: name, Bundle: bundle})
		}
		g := &groups[i]
		// Each process value is finite and fits in its type, but the
		// group total can still overflow: two 1e308 %CPU values become
		// +Inf, and --json then fails for every group. RSS wraps the
		// same way, which would hide a huge app from mem hooks.
		if sum := g.CPU + p.CPU; math.IsInf(sum, 0) {
			g.CPU = math.MaxFloat64
		} else {
			g.CPU = sum
		}
		if p.RSS > math.MaxUint64-g.RSS {
			g.RSS = math.MaxUint64
		} else {
			g.RSS += p.RSS
		}
		g.Procs = append(g.Procs, p)
	}
	for i := range groups {
		// Round away float noise from summing so equal totals sort as equal.
		groups[i].CPU = roundTenth(groups[i].CPU)
		sortProcs(groups[i].Procs)
	}
	return groups
}

// classify returns the grouping key, display name and bundle path for a
// ps comm value.
func classify(comm string) (key, name, bundle string) {
	if b, n, ok := appBundle(comm); ok {
		// Key stays the raw path so two bundles that differ only by a
		// control character stay two groups. Name and bundle are what
		// get printed and handed to hooks.
		return b, sanitizeTerm(n), sanitizeTerm(b)
	}
	n := processName(comm)
	return n, sanitizeTerm(n), ""
}

// appBundle finds the outermost .app bundle in an executable path.
//
// Helpers live in bundles nested inside the app, e.g.
//
//	/Applications/Google Chrome.app/Contents/Frameworks/Google Chrome
//	Framework.framework/Versions/X/Helpers/Google Chrome Helper (GPU).app/
//	Contents/MacOS/Google Chrome Helper (GPU)
//
// so the first path component ending in ".app" is the one the user thinks
// of as the app. The last component is the executable itself and is never
// treated as a bundle.
func appBundle(comm string) (bundlePath, name string, ok bool) {
	if !strings.Contains(comm, "/") {
		return "", "", false
	}
	parts := strings.Split(comm, "/")
	for i, part := range parts[:len(parts)-1] {
		if len(part) > len(".app") && strings.EqualFold(part[len(part)-4:], ".app") {
			return strings.Join(parts[:i+1], "/"), part[:len(part)-4], true
		}
	}
	return "", "", false
}

// processName is the display name for a process that is not part of an app
// bundle. On macOS comm is usually a full path; on Linux it is already a
// short task name that may itself contain slashes (kworker/0:1), so only
// things that look like paths are shortened.
func processName(comm string) string {
	name := comm
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "./") || strings.HasPrefix(name, "../") {
		name = path.Base(name)
	}
	// Login shells show up as "-zsh".
	if len(name) > 1 && name[0] == '-' {
		name = name[1:]
	}
	return name
}

// visibleProcessName is the process name as shown under an expanded app.
// The grouping key keeps the raw name; this is only the text on screen.
func visibleProcessName(comm string) string {
	return sanitizeTerm(processName(comm))
}

// sortProcs orders a group's processes busiest first.
func sortProcs(procs []Process) {
	sort.SliceStable(procs, func(i, j int) bool {
		a, b := procs[i], procs[j]
		if a.CPU != b.CPU {
			return a.CPU > b.CPU
		}
		if a.RSS != b.RSS {
			return a.RSS > b.RSS
		}
		return a.PID < b.PID
	})
}

// sortKey selects the group ordering.
type sortKey int

const (
	sortCPU sortKey = iota
	sortMem
	sortName
	sortCount
	numSortKeys
)

var sortKeyNames = [numSortKeys]string{"cpu", "mem", "name", "count"}

func (k sortKey) String() string { return sortKeyNames[k] }

// next cycles cpu -> mem -> name -> count -> cpu.
func (k sortKey) next() sortKey { return (k + 1) % numSortKeys }

func parseSortKey(s string) (sortKey, error) {
	for i, name := range sortKeyNames {
		if strings.EqualFold(s, name) {
			return sortKey(i), nil
		}
	}
	return 0, fmt.Errorf("unknown sort key %q (want cpu, mem, name or count)", s)
}

// sortGroups orders groups by the given key, biggest first for the numeric
// keys. Ties fall back to CPU, then memory, then name, so the order is stable
// between refreshes.
func sortGroups(groups []Group, by sortKey) {
	sort.SliceStable(groups, func(i, j int) bool {
		a, b := &groups[i], &groups[j]
		switch by {
		case sortName:
			return lessName(a, b)
		case sortMem:
			if a.RSS != b.RSS {
				return a.RSS > b.RSS
			}
		case sortCount:
			if len(a.Procs) != len(b.Procs) {
				return len(a.Procs) > len(b.Procs)
			}
		}
		if a.CPU != b.CPU {
			return a.CPU > b.CPU
		}
		if a.RSS != b.RSS {
			return a.RSS > b.RSS
		}
		return lessName(a, b)
	})
}

// nameKey folds an app name for comparison. macOS stores paths in NFD, while
// a typed filter is usually NFC, so the same "Übersicht" would not match
// without normalizing. Case folding stays strings.ToLower, which is what
// the filter and the name sort already used.
func nameKey(s string) string {
	return strings.ToLower(norm.NFC.String(s))
}

func lessName(a, b *Group) bool {
	la, lb := nameKey(a.Name), nameKey(b.Name)
	if la != lb {
		return la < lb
	}
	return a.Key < b.Key
}
