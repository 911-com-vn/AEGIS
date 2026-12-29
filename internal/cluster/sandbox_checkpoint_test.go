package cluster

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAG13AndAG14CheckpointExcludesCredentialsAndRestoresOnNewNode(t *testing.T) {
	wsDir := t.TempDir()
	nativeDir := t.TempDir()

	// Create normal workspace code & native session state.
	if err := os.WriteFile(filepath.Join(wsDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nativeDir, "session.json"), []byte(`{"turn":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Plant credential/login files that MUST NEVER appear in any checkpoint archive (AG-14).
	for _, secretPath := range []string{
		filepath.Join(wsDir, ".env"),
		filepath.Join(wsDir, "secret.pem"),
		filepath.Join(nativeDir, "auth.json"),
		filepath.Join(nativeDir, ".credentials.json"),
	} {
		if err := os.WriteFile(secretPath, []byte("TOP_SECRET_LOGIN_TOKEN"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	archive, ref, err := CaptureSandboxCheckpoint(wsDir, nativeDir, CheckpointLimits{})
	if err != nil {
		t.Fatalf("CaptureSandboxCheckpoint: %v", err)
	}
	if len(ref.SHA256) != 64 || ref.Size <= 0 {
		t.Fatalf("unexpected checkpoint ref: %+v", ref)
	}

	// Scan EVERY member in the archive: ZERO credential files allowed!
	gr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(hdr.Name, ".env") || strings.Contains(hdr.Name, "auth.json") ||
			strings.Contains(hdr.Name, "credentials") || strings.Contains(hdr.Name, ".pem") {
			t.Fatalf("AG-14 violation: credential file %q leaked into checkpoint archive!", hdr.Name)
		}
	}
	_ = gr.Close()

	// Restore onto a second node's fresh directories -> identical workspace + native files.
	wsNode2 := t.TempDir()
	nativeNode2 := t.TempDir()
	if err := RestoreSandboxCheckpoint(archive, ref.SHA256, wsNode2, nativeNode2, CheckpointLimits{}); err != nil {
		t.Fatalf("RestoreSandboxCheckpoint: %v", err)
	}
	gotCode, err := os.ReadFile(filepath.Join(wsNode2, "main.go"))
	if err != nil || string(gotCode) != "package main\nfunc main() {}\n" {
		t.Fatalf("restored workspace mismatch: %q err=%v", gotCode, err)
	}
	gotNative, err := os.ReadFile(filepath.Join(nativeNode2, "session.json"))
	if err != nil || string(gotNative) != `{"turn":2}` {
		t.Fatalf("restored native session mismatch: %q err=%v", gotNative, err)
	}
	if _, err := os.Stat(filepath.Join(nativeNode2, "auth.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("auth.json must not exist after restore")
	}
}

func TestAG13RejectsSymlinkEscapeAndCyclesInArchive(t *testing.T) {
	buildTarGz := func(entries []tar.Header) []byte {
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gw)
		for _, h := range entries {
			hc := h
			if err := tw.WriteHeader(&hc); err != nil {
				t.Fatal(err)
			}
		}
		_ = tw.Close()
		_ = gw.Close()
		return buf.Bytes()
	}

	// 1. Direct relative escape out of workspace root.
	escapeArchive := buildTarGz([]tar.Header{
		{Name: "workspace/leak", Typeflag: tar.TypeSymlink, Linkname: "../../etc/passwd"},
	})
	if err := ValidateCheckpointArchive(escapeArchive, "", CheckpointLimits{}); !errors.Is(err, ErrCheckpointSymlinkEscape) {
		t.Fatalf("expected ErrCheckpointSymlinkEscape, got %v", err)
	}

	// 2. Absolute symlink target.
	absArchive := buildTarGz([]tar.Header{
		{Name: "workspace/abs", Typeflag: tar.TypeSymlink, Linkname: "/etc/shadow"},
	})
	if err := ValidateCheckpointArchive(absArchive, "", CheckpointLimits{}); !errors.Is(err, ErrCheckpointSymlinkEscape) {
		t.Fatalf("expected ErrCheckpointSymlinkEscape for absolute symlink, got %v", err)
	}

	// 3. Symlink cycle (>40 hops).
	cycleArchive := buildTarGz([]tar.Header{
		{Name: "workspace/a", Typeflag: tar.TypeSymlink, Linkname: "b"},
		{Name: "workspace/b", Typeflag: tar.TypeSymlink, Linkname: "a"},
	})
	if err := ValidateCheckpointArchive(cycleArchive, "", CheckpointLimits{}); !errors.Is(err, ErrCheckpointSymlinkCycle) {
		t.Fatalf("expected ErrCheckpointSymlinkCycle, got %v", err)
	}
}

type fakeComputeProvider struct {
	containers map[string]bool
}

func (f *fakeComputeProvider) Destroy(_ context.Context, nodeID, containerID string) error {
	delete(f.containers, nodeID+"/"+containerID)
	return nil
}

func (f *fakeComputeProvider) Exists(_ context.Context, nodeID, containerID string) (bool, error) {
	return f.containers[nodeID+"/"+containerID], nil
}

func TestAG14NodeFailoverAndResurrectedNodeFencedOut(t *testing.T) {
	ctx := context.Background()
	blobs := NewMemoryCheckpointStore()
	compute := &fakeComputeProvider{containers: map[string]bool{
		"node_1/ctr_1": true,
		"node_2/ctr_2": true,
	}}
	coord := NewSandboxCoordinator(5*time.Minute, blobs, compute)

	// Step 1 runs on node_1 and commits checkpoint.
	lease1, err := coord.ClaimOrReplace("sess_wi_1", "node_1", "ctr_1", func(string) bool { return true })
	if err != nil || lease1.Generation != 1 || lease1.ColdReplaced {
		t.Fatalf("lease1 = %+v err=%v", lease1, err)
	}
	ws1 := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws1, "step1.txt"), []byte("from node_1"), 0o644)
	arch, ref, err := CaptureSandboxCheckpoint(ws1, "", CheckpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if err := coord.CommitTurnCheckpoint(ctx, "sess_wi_1", lease1.Generation, ref, arch); err != nil {
		t.Fatalf("CommitTurnCheckpoint: %v", err)
	}

	// node_1 dies -> Step 2 cold-replaces onto node_2 from latest checkpoint!
	lease2, err := coord.ClaimOrReplace("sess_wi_1", "node_2", "ctr_2", func(nodeID string) bool { return nodeID != "node_1" })
	if err != nil || !lease2.ColdReplaced || lease2.NodeID != "node_2" || lease2.Generation <= lease1.Generation || lease2.Checkpoint == nil {
		t.Fatalf("expected cold replacement on node_2 with checkpoint, got %+v err=%v", lease2, err)
	}
	savedArch, err := blobs.Get(ctx, lease2.Checkpoint.SHA256)
	if err != nil {
		t.Fatalf("load checkpoint on node_2: %v", err)
	}
	ws2 := t.TempDir()
	if err := RestoreSandboxCheckpoint(savedArch, lease2.Checkpoint.SHA256, ws2, "", CheckpointLimits{}); err != nil {
		t.Fatalf("restore on node_2: %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(ws2, "step1.txt"))
	if string(got) != "from node_1" {
		t.Fatalf("node_2 workspace did not get step1 artifact: %q", got)
	}

	// Resurrected node_1 (generation 1) MUST be fenced out from publishing or checkpointing!
	if err := coord.CanPublishResult("sess_wi_1", lease1.Generation); !errors.Is(err, ErrSandboxStaleGeneration) {
		t.Fatalf("resurrected node_1 must be rejected with ErrSandboxStaleGeneration, got %v", err)
	}
	if err := coord.CommitTurnCheckpoint(ctx, "sess_wi_1", lease1.Generation, ref, arch); !errors.Is(err, ErrSandboxStaleGeneration) {
		t.Fatalf("resurrected node_1 checkpoint commit must be rejected, got %v", err)
	}

	// 4-step FencedStop destroys container on node_2 and fences out node_2 too.
	if err := coord.FencedStop(ctx, "sess_wi_1"); err != nil {
		t.Fatalf("FencedStop: %v", err)
	}
	if compute.containers["node_2/ctr_2"] {
		t.Fatalf("FencedStop did not destroy node_2 container")
	}
	if err := coord.CanPublishResult("sess_wi_1", lease2.Generation); !errors.Is(err, ErrSandboxStaleGeneration) {
		t.Fatalf("stopped node_2 must not be able to publish results, got %v", err)
	}
}
