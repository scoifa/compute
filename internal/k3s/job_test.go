package k3s

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/scoifa/compute/internal/store"
	"github.com/scoifa/compute/internal/work"
)

func TestBuildJobEnforcesPoolIsolationAndSecurityBounds(t *testing.T) {
	cfg := Config{
		Namespace:      DefaultNamespace,
		Pool:           TrustedPoolLabel,
		Image:          "scoifa-compute-worker:0.1.0",
		ServiceAccount: "compute-workload",
		MemoryMiB:      128,
		CPUMillis:      500,
		DeadlineSec:    60,
	}
	assignment := store.Assignment{
		Job:     "ABCDEFGHIJKLMNOPQRSTUVWXYZ",
		Attempt: "234567ABCDEFGHIJKLMNOPQRST",
		Tile: work.Tile{
			Spec:  work.Spec{Kind: work.Kind, Width: 64, Height: 64, Rows: 16, Iterations: 64},
			Start: 0,
			End:   16,
		},
	}

	manifest, err := BuildJob(cfg, assignment)
	if err != nil {
		t.Fatalf("BuildJob: %v", err)
	}
	if manifest.Metadata.Namespace != DefaultNamespace || manifest.Metadata.Name != "compute-attempt-234567abcdefghijklmnopqrst" {
		t.Fatalf("unexpected job metadata: %+v", manifest.Metadata)
	}
	if manifest.Spec.BackoffLimit != 0 || manifest.Spec.ActiveDeadlineSeconds != 60 {
		t.Fatalf("unexpected retry/deadline settings: %+v", manifest.Spec)
	}
	pod := manifest.Spec.Template.Spec
	if pod.AutomountServiceAccountToken || pod.RestartPolicy != "Never" {
		t.Fatalf("pod spec violates isolation invariants: %+v", pod)
	}
	sc := pod.Containers[0].SecurityContext
	if !sc.RunAsNonRoot || !sc.ReadOnlyRootFilesystem || sc.AllowPrivilegeEscalation || sc.RunAsUser != 65532 {
		t.Fatalf("container security context not hardened: %+v", sc)
	}
	raw, err := json.Marshal(manifest)
	if err != nil || !strings.Contains(string(raw), `"scoifa.org/pool":"trusted-k3s"`) {
		t.Fatalf("missing trusted-k3s pool label in %s (%v)", string(raw), err)
	}

	cancelPath, err := CancelPath(DefaultNamespace, assignment.Attempt)
	if err != nil || cancelPath != "/apis/batch/v1/namespaces/scoifa-compute-trusted/jobs/compute-attempt-234567abcdefghijklmnopqrst?propagationPolicy=Foreground" {
		t.Fatalf("unexpected cancel path: %q (%v)", cancelPath, err)
	}
}

func TestBuildJobRejectsCrossPoolAndMutableImages(t *testing.T) {
	assignment := store.Assignment{
		Job:     "ABCDEFGHIJKLMNOPQRSTUVWXYZ",
		Attempt: "234567ABCDEFGHIJKLMNOPQRST",
		Tile: work.Tile{
			Spec:  work.Spec{Kind: work.Kind, Width: 64, Height: 64, Rows: 16, Iterations: 64},
			Start: 0,
			End:   16,
		},
	}

	base := Config{
		Namespace:      DefaultNamespace,
		Pool:           TrustedPoolLabel,
		Image:          "scoifa-compute-worker:0.1.0",
		ServiceAccount: "compute-workload",
		MemoryMiB:      128,
		CPUMillis:      500,
		DeadlineSec:    60,
	}

	crossPool := base
	crossPool.Pool = "volunteer"
	if _, err := BuildJob(crossPool, assignment); err == nil {
		t.Fatal("accepted volunteer pool in K3s adapter")
	}

	mutableImg := base
	mutableImg.Image = "scoifa-compute-worker:latest"
	if _, err := BuildJob(mutableImg, assignment); err == nil {
		t.Fatal("accepted mutable :latest image tag")
	}

	badAttempt := assignment
	badAttempt.Attempt = "../escape"
	if _, err := BuildJob(base, badAttempt); err == nil {
		t.Fatal("accepted invalid attempt ID")
	}
}
