package core

import (
	"path"
	"strings"
)

func HomeRelative(name string) bool {
	return name == "~" || strings.HasPrefix(name, "~/")
}

// ExpandHome replaces a home prefix without cleaning or interpreting its suffix.
func ExpandHome(name, home string) (string, bool) {
	if !HomeRelative(name) {
		return name, true
	}
	if !path.IsAbs(home) || strings.ContainsRune(home, 0) {
		return name, false
	}
	if name == "~" {
		return home, true
	}
	return strings.TrimRight(home, "/") + name[1:], true
}
