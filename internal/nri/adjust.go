package nri

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	api "github.com/containerd/nri/pkg/api"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
)

// Adjuster turns a pod's module annotations into a container adjustment.
type Adjuster struct{}

var maskOptions = []string{"ro", "nosuid", "nodev", "noexec", "size=0"}

type resolvedEntry struct {
	mv      ModuleValue
	loadIdx int
}

// Adjust returns nil for containers that load no modules.
func (a *Adjuster) Adjust(pod *api.PodSandbox, ctr *api.Container) (*api.ContainerAdjustment, error) {
	anns := pod.GetAnnotations()
	var keys []string
	for k := range anns {
		if strings.HasPrefix(k, v1.AnnotationResolvedPrefix) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	sort.Strings(keys)

	loadOrder := parseLoadOrder(anns[v1.AnnotationLoad])
	mods := make([]resolvedEntry, 0, len(keys))
	for _, k := range keys {
		family := strings.TrimPrefix(k, v1.AnnotationResolvedPrefix)
		mv, err := ParseValue(anns[k])
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(mv.Name, family+"-") {
			return nil, fmt.Errorf("module annotation %s=%s does not name a module of family %q", k, anns[k], family)
		}
		idx := math.MaxInt
		if i, ok := loadOrder[mv.Name]; ok && i < idx {
			idx = i
		}
		if i, ok := loadOrder[family]; ok && i < idx {
			idx = i
		}
		mods = append(mods, resolvedEntry{mv: mv, loadIdx: idx})
	}
	if !slices.Contains(strings.Split(anns[v1.AnnotationContainers], ","), ctr.GetName()) &&
		!hasAllModuleMounts(ctr.GetMounts(), mods) {
		return nil, nil
	}

	// ISAMBARD_MODULES matches status.resolved.modules / Lmod LOADEDMODULES:
	// dependencies first (ascending rank), then user load order, then name.
	loaded := slices.Clone(mods)
	slices.SortFunc(loaded, func(a, b resolvedEntry) int {
		if a.mv.Rank != b.mv.Rank {
			return cmp.Compare(a.mv.Rank, b.mv.Rank)
		}
		if a.loadIdx != b.loadIdx {
			return cmp.Compare(a.loadIdx, b.loadIdx)
		}
		return cmp.Compare(a.mv.Name, b.mv.Name)
	})
	names := make([]string, len(loaded))
	for i, m := range loaded {
		names[i] = m.mv.Name
	}

	// LD_LIBRARY_PATH and masks process dependents first (descending rank),
	// breaking equal-rank ties by left-to-right load order, then name.
	slices.SortFunc(mods, func(a, b resolvedEntry) int {
		if a.mv.Rank != b.mv.Rank {
			return cmp.Compare(b.mv.Rank, a.mv.Rank)
		}
		if a.loadIdx != b.loadIdx {
			return cmp.Compare(a.loadIdx, b.loadIdx)
		}
		return cmp.Compare(a.mv.Name, b.mv.Name)
	})

	adj := &api.ContainerAdjustment{}
	var libDirs, binDirs []string
	seenMask := map[string]bool{}
	for _, e := range mods {
		libDirs = append(libDirs, e.mv.Lib...)
		binDirs = append(binDirs, e.mv.Bin...)
		for _, p := range e.mv.Mask {
			if seenMask[p] {
				continue
			}
			seenMask[p] = true
			adj.AddMount(&api.Mount{Destination: p, Type: "tmpfs", Source: "tmpfs", Options: maskOptions})
		}
	}
	if len(libDirs) > 0 {
		adj.RemoveEnv(v1.EnvLDLibraryPath)
		adj.AddEnv(v1.EnvLDLibraryPath, PrependLibraryPath(ctr.GetEnv(), libDirs))
	}
	if len(binDirs) > 0 {
		adj.RemoveEnv(v1.EnvPath)
		adj.AddEnv(v1.EnvPath, PrependColonPath(ctr.GetEnv(), v1.EnvPath, binDirs, DefaultPath))
	}
	adj.RemoveEnv(v1.EnvLoadedModules)
	adj.AddEnv(v1.EnvLoadedModules, strings.Join(names, ":"))
	return adj, nil
}

func hasAllModuleMounts(mounts []*api.Mount, mods []resolvedEntry) bool {
	if len(mods) == 0 {
		return false
	}
	dests := make(map[string]bool, len(mounts))
	for _, m := range mounts {
		dests[m.GetDestination()] = true
	}
	for _, e := range mods {
		if !dests[e.mv.Mount] {
			return false
		}
	}
	return true
}

func parseLoadOrder(raw string) map[string]int {
	order := map[string]int{}
	idx := 0
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, exists := order[s]; !exists {
			order[s] = idx
		}
		idx++
	}
	return order
}
