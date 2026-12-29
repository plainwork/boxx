package devapp

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CompletePath completes a folder path the way a shell's tab does. It
// returns the input extended by the longest prefix shared by every matching
// folder (with a trailing / when exactly one matches), and the names of the
// matching folders when there is more than one.
//
// Only folders are offered. Hidden ones are left out unless the typed part
// starts with a dot. Matching ignores case, as macOS's file system does. The
// input keeps the form it was typed in (~/…, ./…, /…).
func CompletePath(input string) (string, []string) {
	if !LooksLikePath(input) {
		return input, nil
	}
	if input == "~" {
		return "~/", nil
	}
	dirPart, prefix := input, ""
	if i := strings.LastIndex(input, "/"); i >= 0 {
		dirPart, prefix = input[:i+1], input[i+1:]
	} else {
		dirPart = "" // "." or ".." with no slash yet
		prefix = input
	}

	dir := expandHome(dirPart)
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return input, nil
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(prefix, ".") {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(prefix)) {
			continue
		}
		if isDir(filepath.Join(dir, name), e) {
			names = append(names, name)
		}
	}
	if dirPart == "" && (prefix == "." || prefix == "..") {
		// "." and ".." themselves: finish them as folders.
		return prefix + "/", nil
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	switch len(names) {
	case 0:
		return input, nil
	case 1:
		return dirPart + names[0] + "/", nil
	}
	common := names[0]
	for _, n := range names[1:] {
		common = commonPrefixFold(common, n)
	}
	if len(common) < len(prefix) {
		common = prefix // matched case-insensitively; keep what was typed
	}
	return dirPart + common, names
}

// isDir follows symlinks, so a linked project folder counts.
func isDir(path string, e os.DirEntry) bool {
	if e.IsDir() {
		return true
	}
	if e.Type()&os.ModeSymlink != 0 {
		fi, err := os.Stat(path)
		return err == nil && fi.IsDir()
	}
	return false
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return home + strings.TrimPrefix(p, "~")
		}
	}
	return p
}

// commonPrefixFold is the longest prefix of a that b shares, ignoring case.
func commonPrefixFold(a, b string) string {
	ar, br := []rune(a), []rune(b)
	n := 0
	for n < len(ar) && n < len(br) && strings.EqualFold(string(ar[n]), string(br[n])) {
		n++
	}
	return string(ar[:n])
}
