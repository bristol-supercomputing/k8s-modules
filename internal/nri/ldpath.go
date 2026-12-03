package nri

import (
	"strings"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
)

// DefaultPath is used when a container has no PATH set before module prepend.
const DefaultPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// PrependLibraryPath returns dirs followed by the container's current
// LD_LIBRARY_PATH, without duplicates or empty entries. The first
// LD_LIBRARY_PATH in env wins, matching glibc getenv.
func PrependLibraryPath(env []string, dirs []string) string {
	return PrependColonPath(env, v1.EnvLDLibraryPath, dirs, "")
}

// PrependColonPath returns dirs followed by the first key= value in env (or
// fallback when key is unset or empty), without duplicates or empty entries.
func PrependColonPath(env []string, key string, dirs []string, fallback string) string {
	var current string
	prefix := key + "="
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, prefix); ok {
			current = v
			break
		}
	}
	if current == "" {
		current = fallback
	}
	seen := map[string]bool{}
	var out []string
	add := func(d string) {
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	for _, d := range dirs {
		add(d)
	}
	for d := range strings.SplitSeq(current, ":") {
		add(d)
	}
	return strings.Join(out, ":")
}
