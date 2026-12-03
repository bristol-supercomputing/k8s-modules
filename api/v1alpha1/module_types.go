package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

const (
	LabelFamily  = "modules.isambard.ac.uk/family"
	LabelDefault = "modules.isambard.ac.uk/default"

	AnnotationLoad           = "modules.isambard.ac.uk/load"
	AnnotationResolvedPrefix = "resolved.modules.isambard.ac.uk/"
	AnnotationEnvPrefix      = "env.modules.isambard.ac.uk/"

	MountRoot        = "/opt/modules"
	EnvLDLibraryPath = "LD_LIBRARY_PATH"
	EnvPath          = "PATH"
	EnvLoadedModules = "ISAMBARD_MODULES"

	AnnotationContainers      = "modules.isambard.ac.uk/containers"
	AnnotationLoadContainers  = "modules.isambard.ac.uk/load-containers"
	AnnotationRequiredPlugins = "required-plugins.noderesource.dev/pod"
	RequiredPluginsValue      = `["modules"]`
	NRIPluginName             = "modules"

	ConditionResolved     = "Resolved"
	ConditionConflictFree = "ConflictFree"
)

// Module is a versioned bundle of shared libraries that pods can load.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="Family",type=string,JSONPath=`.spec.family`
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`
// +kubebuilder:printcolumn:name="Resolved",type=string,JSONPath=`.status.conditions[?(@.type=="Resolved")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Resolved")].reason`
// +kubebuilder:validation:XValidation:rule="self.metadata.name == self.spec.family + '-' + self.spec.version",message="metadata.name must be <spec.family>-<spec.version>"
type Module struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ModuleSpec   `json:"spec"`
	Status ModuleStatus `json:"status,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec is immutable"
// +kubebuilder:validation:XValidation:rule="!has(self.dependsOn) || !((self.family + '-' + self.version) in self.dependsOn)",message="a module cannot depend on itself"
type ModuleSpec struct {
	// +kubebuilder:validation:MaxLength=40
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`
	Family string `json:"family"`
	// +kubebuilder:validation:MaxLength=20
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Version string `json:"version"`

	Source ModuleSource `json:"source"`

	// DependsOn lists exact Module names.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`
	DependsOn []string `json:"dependsOn,omitempty"`

	// +optional
	Env *ModuleEnv `json:"env,omitempty"`

	// MaskPaths are absolute container directory paths hidden under an empty read-only tmpfs.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=256
	// +kubebuilder:validation:items:Pattern=`^/[A-Za-z0-9._+-]+(/[A-Za-z0-9._+-]+)*$`
	// +kubebuilder:validation:XValidation:rule="self.all(p, !p.split('/').exists(s, s == '.' || s == '..'))",message="maskPaths entries must not contain '.' or '..' segments"
	// +kubebuilder:validation:XValidation:rule="self.all(p, p != '/opt' && p != '/opt/modules' && !p.startsWith('/opt/modules/') && p != '/proc' && !p.startsWith('/proc/') && p != '/sys' && !p.startsWith('/sys/') && p != '/dev' && !p.startsWith('/dev/'))",message="maskPaths may not target /opt, /opt/modules, /proc, /sys or /dev"
	MaskPaths []string `json:"maskPaths,omitempty"`

	// +optional
	Access *ModuleAccess `json:"access,omitempty"`
}

type ModuleSource struct {
	Image ImageSource `json:"image"`
}

type ImageSource struct {
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^[^;:\s]+(:[0-9]+)?(/[^;:\s]+)+@sha256:[a-f0-9]{64}$`
	// +kubebuilder:validation:XValidation:rule="!self.split('@')[0].split('/').exists(s, s == '' || s == '.' || s == '..')",message="image reference must not contain empty, '.' or '..' path segments"
	Reference string `json:"reference"`
}

type ModuleEnv struct {
	// PrependPath maps LD_LIBRARY_PATH and PATH to paths relative to the mount path.
	// +optional
	// +kubebuilder:validation:MaxProperties=2
	// +kubebuilder:validation:XValidation:rule="self.all(k, k in ['LD_LIBRARY_PATH', 'PATH'])",message="only LD_LIBRARY_PATH and PATH may be prepended"
	// +kubebuilder:validation:XValidation:rule="self.all(k, self[k].all(p, !p.split('/').exists(s, s == '.' || s == '..')))",message="prependPath entries must not contain '.' or '..' segments"
	PrependPath map[string]PathList `json:"prependPath,omitempty"`

	// +optional
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.size() <= 63 && k.matches('^[A-Za-z][A-Za-z0-9_]*[A-Za-z0-9]$'))",message="env.set names must match ^[A-Za-z][A-Za-z0-9_]*[A-Za-z0-9]$ and be at most 63 characters"
	// +kubebuilder:validation:XValidation:rule="self.all(k, !k.startsWith('LD_') && !k.startsWith('KUBERNETES_') && !(k in ['PATH', 'GLIBC_TUNABLES', 'ISAMBARD_MODULES', 'HOME', 'USER', 'PWD', 'TMPDIR', 'HOSTNAME', 'SHLVL', 'TERM']))",message="env.set may not set LD_*, KUBERNETES_*, PATH, GLIBC_TUNABLES, ISAMBARD_MODULES, HOME, USER, PWD, TMPDIR, HOSTNAME, SHLVL or TERM"
	// +kubebuilder:validation:XValidation:rule="self.all(k, self[k].size() <= 4096)",message="env.set values must be at most 4096 characters"
	Set map[string]string `json:"set,omitempty"`
}

// PathList is a list of relative paths.
// +kubebuilder:validation:MaxItems=16
// +kubebuilder:validation:items:MaxLength=256
// +kubebuilder:validation:items:Pattern=`^[A-Za-z0-9._+-][A-Za-z0-9._/+-]*$`
type PathList []string

type ModuleAccess struct {
	// MatchLabels are namespace labels; empty means every namespace.
	// +optional
	// +kubebuilder:validation:MaxProperties=16
	MatchLabels map[string]string `json:"matchLabels,omitempty"`
}

type ModuleStatus struct {
	// +optional
	Resolved *Resolved `json:"resolved,omitempty"`
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Resolved is the flattened closure of a Module.
type Resolved struct {
	Modules []string `json:"modules"`
	// +optional
	Volumes []ResolvedVolume `json:"volumes,omitempty"`
	// +optional
	Mounts []ResolvedMount `json:"mounts,omitempty"`
	// +optional
	Env         []ResolvedEnvVar  `json:"env,omitempty"`
	Annotations map[string]string `json:"annotations"`
}

type ResolvedVolume struct {
	Name      string `json:"name"`
	Reference string `json:"reference"`
}

type ResolvedMount struct {
	Name      string `json:"name"`
	MountPath string `json:"mountPath"`
}

type ResolvedEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// +kubebuilder:object:root=true
type ModuleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Module `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Module{}, &ModuleList{})
}
