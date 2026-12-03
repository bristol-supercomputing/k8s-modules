// Package nri is the module system's NRI plugin: it applies the modules a
// pod's resolved.modules.isambard.ac.uk annotations name when its containers
// are created.
package nri

import (
	"fmt"
	"strconv"
	"strings"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
)

// ModuleValue is one parsed resolved.modules.isambard.ac.uk/<family> value.
type ModuleValue struct {
	Name  string
	Rank  int
	Mount string
	Lib   []string
	Bin   []string
	Mask  []string
}

// ParseValue parses "name;rank=N;mount=M[;lib=a:b][;bin=a:b][;mask=a:b]".
func ParseValue(v string) (ModuleValue, error) {
	parts := strings.Split(v, ";")
	mv := ModuleValue{Name: parts[0], Rank: -1}
	seen := map[string]bool{}
	for _, p := range parts[1:] {
		k, val, ok := strings.Cut(p, "=")
		if !ok {
			return mv, fmt.Errorf("malformed module annotation field %q", p)
		}
		if seen[k] {
			return mv, fmt.Errorf("duplicate module annotation field %q", k)
		}
		seen[k] = true
		switch k {
		case "rank":
			n, err := strconv.Atoi(val)
			if err != nil {
				return mv, fmt.Errorf("malformed rank %q", val)
			}
			mv.Rank = n
		case "mount":
			mv.Mount = val
		case "lib":
			mv.Lib = strings.Split(val, ":")
		case "bin":
			mv.Bin = strings.Split(val, ":")
		case "mask":
			mv.Mask = strings.Split(val, ":")
		default:
			return mv, fmt.Errorf("unknown module annotation field %q", k)
		}
	}
	if mv.Name == "" || mv.Rank < 0 || mv.Mount == "" {
		return mv, fmt.Errorf("module annotation %q lacks name, rank or mount", v)
	}
	if !strings.HasPrefix(mv.Mount, v1.MountRoot+"/") || hasBadPathSegments(mv.Mount) {
		return mv, fmt.Errorf("invalid mount path %q in module annotation %q", mv.Mount, v)
	}
	for _, l := range mv.Lib {
		if !strings.HasPrefix(l, mv.Mount+"/") || hasBadPathSegments(l) {
			return mv, fmt.Errorf("invalid lib path %q in module annotation %q", l, v)
		}
	}
	for _, b := range mv.Bin {
		if !strings.HasPrefix(b, mv.Mount+"/") || hasBadPathSegments(b) {
			return mv, fmt.Errorf("invalid bin path %q in module annotation %q", b, v)
		}
	}
	for _, m := range mv.Mask {
		if !validMaskPath(m) {
			return mv, fmt.Errorf("invalid mask path %q in module annotation %q", m, v)
		}
	}
	return mv, nil
}

func hasBadPathSegments(p string) bool {
	if !strings.HasPrefix(p, "/") || p == "/" {
		return true
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func validMaskPath(p string) bool {
	if hasBadPathSegments(p) {
		return false
	}
	for _, forbidden := range []string{"/opt", "/opt/modules", "/proc", "/sys", "/dev"} {
		if p == forbidden {
			return false
		}
	}
	for _, prefix := range []string{"/opt/modules/", "/proc/", "/sys/", "/dev/"} {
		if strings.HasPrefix(p, prefix) {
			return false
		}
	}
	return true
}
