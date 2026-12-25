package k3s

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/scoifa/compute/internal/store"
)

const (
	DefaultNamespace = "scoifa-compute-trusted"
	TrustedPoolLabel = "trusted-k3s"
	maxDeadlineSec   = 300
)

var (
	dnsLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	attemptPattern  = regexp.MustCompile(`^[A-Z2-7]{26}$`)
)

// Config defines the isolated K3s namespace, identity, and resource bounds for
// executing reviewed trusted-pool compute attempts as Kubernetes Jobs.
type Config struct {
	Namespace      string
	Pool           string
	Image          string
	ServiceAccount string
	MemoryMiB      int
	CPUMillis      int
	DeadlineSec    int
}

// JobManifest is a deterministic, JSON-serializable batch/v1 Job specification.
type JobManifest struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   ObjectMeta      `json:"metadata"`
	Spec       JobSpecManifest `json:"spec"`
}

type ObjectMeta struct {
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Labels    map[string]string `json:"labels"`
}

type JobSpecManifest struct {
	BackoffLimit            int             `json:"backoffLimit"`
	ActiveDeadlineSeconds   int             `json:"activeDeadlineSeconds"`
	TTLSecondsAfterFinished int             `json:"ttlSecondsAfterFinished"`
	Template                PodTemplateSpec `json:"template"`
}

type PodTemplateSpec struct {
	Metadata ObjectMeta      `json:"metadata"`
	Spec     PodSpecManifest `json:"spec"`
}

type PodSpecManifest struct {
	ServiceAccountName           string              `json:"serviceAccountName"`
	AutomountServiceAccountToken bool                `json:"automountServiceAccountToken"`
	RestartPolicy                string              `json:"restartPolicy"`
	Containers                   []ContainerManifest `json:"containers"`
}

type ContainerManifest struct {
	Name            string               `json:"name"`
	Image           string               `json:"image"`
	ImagePullPolicy string               `json:"imagePullPolicy"`
	Args            []string             `json:"args"`
	SecurityContext SecurityContextSpec  `json:"securityContext"`
	Resources       ResourceRequirements `json:"resources"`
}

type SecurityContextSpec struct {
	RunAsNonRoot             bool             `json:"runAsNonRoot"`
	RunAsUser                int              `json:"runAsUser"`
	RunAsGroup               int              `json:"runAsGroup"`
	ReadOnlyRootFilesystem   bool             `json:"readOnlyRootFilesystem"`
	AllowPrivilegeEscalation bool             `json:"allowPrivilegeEscalation"`
	Capabilities             CapabilitiesSpec `json:"capabilities"`
}

type CapabilitiesSpec struct {
	Drop []string `json:"drop"`
}

type ResourceRequirements struct {
	Requests map[string]string `json:"requests"`
	Limits   map[string]string `json:"limits"`
}

// Validate checks that K3s trusted-pool configuration enforces namespace
// isolation, never targets the volunteer pool, and avoids mutable :latest tags.
func (c Config) Validate() error {
	if !dnsLabelPattern.MatchString(c.Namespace) {
		return fmt.Errorf("invalid Kubernetes namespace %q", c.Namespace)
	}
	if c.Pool != TrustedPoolLabel {
		return fmt.Errorf("K3s adapter only serves pool %q, refusing %q", TrustedPoolLabel, c.Pool)
	}
	if c.Image == "" || strings.HasSuffix(c.Image, ":latest") || strings.ContainsAny(c.Image, " \t\n") {
		return fmt.Errorf("workload image must be explicitly versioned or digest-pinned: %q", c.Image)
	}
	if !dnsLabelPattern.MatchString(c.ServiceAccount) {
		return fmt.Errorf("invalid service account %q", c.ServiceAccount)
	}
	if c.MemoryMiB < 32 || c.MemoryMiB > 4096 {
		return fmt.Errorf("memory limit must be between 32 and 4096 MiB")
	}
	if c.CPUMillis < 100 || c.CPUMillis > 4000 {
		return fmt.Errorf("CPU limit must be between 100 and 4000 millicores")
	}
	if c.DeadlineSec < 10 || c.DeadlineSec > maxDeadlineSec {
		return fmt.Errorf("deadline must be between 10 and %d seconds", maxDeadlineSec)
	}
	return nil
}

// JobName derives a deterministic DNS-1123 Job name from a coordinator attempt ID.
func JobName(attempt string) (string, error) {
	if !attemptPattern.MatchString(attempt) {
		return "", errors.New("invalid coordinator attempt identifier")
	}
	return "compute-attempt-" + strings.ToLower(attempt), nil
}

// CancelPath returns the scoped Kubernetes API path to foreground-delete a
// running Job when the coordinator cancels or expires an attempt.
func CancelPath(namespace, attempt string) (string, error) {
	if !dnsLabelPattern.MatchString(namespace) {
		return "", fmt.Errorf("invalid Kubernetes namespace %q", namespace)
	}
	name, err := JobName(attempt)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("/apis/batch/v1/namespaces/%s/jobs/%s?propagationPolicy=Foreground", namespace, name), nil
}

// BuildJob translates one coordinator assignment into a restricted batch/v1 Job
// with backoffLimit=0 so coordinator lease fencing remains the single source of
// truth for retries.
func BuildJob(cfg Config, a store.Assignment) (JobManifest, error) {
	if err := cfg.Validate(); err != nil {
		return JobManifest{}, err
	}
	if err := a.Tile.Validate(); err != nil {
		return JobManifest{}, fmt.Errorf("invalid assignment tile: %w", err)
	}
	name, err := JobName(a.Attempt)
	if err != nil {
		return JobManifest{}, err
	}
	labels := map[string]string{
		"app.kubernetes.io/part-of":   "scoifa-compute",
		"app.kubernetes.io/component": "trusted-worker",
		"scoifa.org/pool":             TrustedPoolLabel,
		"scoifa.org/job-id":           strings.ToLower(a.Job),
	}
	mem := fmt.Sprintf("%dMi", cfg.MemoryMiB)
	cpu := fmt.Sprintf("%dm", cfg.CPUMillis)
	return JobManifest{
		APIVersion: "batch/v1",
		Kind:       "Job",
		Metadata: ObjectMeta{
			Name:      name,
			Namespace: cfg.Namespace,
			Labels:    labels,
		},
		Spec: JobSpecManifest{
			BackoffLimit:            0,
			ActiveDeadlineSeconds:   cfg.DeadlineSec,
			TTLSecondsAfterFinished: 60,
			Template: PodTemplateSpec{
				Metadata: ObjectMeta{
					Name:      name,
					Namespace: cfg.Namespace,
					Labels:    labels,
				},
				Spec: PodSpecManifest{
					ServiceAccountName:           cfg.ServiceAccount,
					AutomountServiceAccountToken: false,
					RestartPolicy:                "Never",
					Containers: []ContainerManifest{
						{
							Name:            "workload",
							Image:           cfg.Image,
							ImagePullPolicy: "IfNotPresent",
							Args: []string{
								"--attempt", a.Attempt,
								"--kind", a.Tile.Spec.Kind,
								"--width", strconv.Itoa(a.Tile.Spec.Width),
								"--height", strconv.Itoa(a.Tile.Spec.Height),
								"--iterations", strconv.Itoa(a.Tile.Spec.Iterations),
								"--start", strconv.Itoa(a.Tile.Start),
								"--end", strconv.Itoa(a.Tile.End),
							},
							SecurityContext: SecurityContextSpec{
								RunAsNonRoot:             true,
								RunAsUser:                65532,
								RunAsGroup:               65532,
								ReadOnlyRootFilesystem:   true,
								AllowPrivilegeEscalation: false,
								Capabilities:             CapabilitiesSpec{Drop: []string{"ALL"}},
							},
							Resources: ResourceRequirements{
								Requests: map[string]string{"cpu": cpu, "memory": mem},
								Limits:   map[string]string{"cpu": cpu, "memory": mem},
							},
						},
					},
				},
			},
		},
	}, nil
}
