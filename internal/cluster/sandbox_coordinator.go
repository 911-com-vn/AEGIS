package cluster

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	SandboxPhaseRunning  = "running"
	SandboxPhaseWarm     = "warm_paused"
	SandboxPhaseStopping = "stopping"
	SandboxPhaseStopped  = "stopped"
)

var (
	// ErrSandboxStaleGeneration blocks a resurrected node from an older
	// generation from committing checkpoints or publishing results (AG-14).
	ErrSandboxStaleGeneration = errors.New("sandbox_stale_generation")
	ErrSandboxStopping        = errors.New("sandbox_stopping")
	ErrSandboxNoCheckpoint    = errors.New("sandbox_no_checkpoint")
)

// SandboxLease represents one fenced ownership generation for a logical session
// or work item across a multi-node cluster (AG-14).
type SandboxLease struct {
	SessionID    string         `json:"session_id"`
	NodeID       string         `json:"node_id"`
	ContainerID  string         `json:"container_id"`
	Generation   int64          `json:"generation"`
	Phase        string         `json:"phase"`
	WarmUntil    time.Time      `json:"warm_until,omitempty"`
	Checkpoint   *CheckpointRef `json:"checkpoint,omitempty"`
	ColdReplaced bool           `json:"cold_replaced,omitempty"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

// ComputeProvider abstracts pausing, destroying, and confirming removal of a
// sandbox container on a node.
type ComputeProvider interface {
	Destroy(ctx context.Context, nodeID, containerID string) error
	Exists(ctx context.Context, nodeID, containerID string) (bool, error)
}

// CheckpointBlobStore stores immutable content-addressed checkpoint bytes.
type CheckpointBlobStore interface {
	Put(ctx context.Context, ref CheckpointRef, data []byte) error
	Get(ctx context.Context, sha256 string) ([]byte, error)
}

// MemoryCheckpointStore is a thread-safe in-memory CheckpointBlobStore for tests and single-node setups.
type MemoryCheckpointStore struct {
	mu    sync.RWMutex
	blobs map[string][]byte
}

func NewMemoryCheckpointStore() *MemoryCheckpointStore {
	return &MemoryCheckpointStore{blobs: map[string][]byte{}}
}

func (m *MemoryCheckpointStore) Put(_ context.Context, ref CheckpointRef, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]byte, len(data))
	copy(cp, data)
	m.blobs[ref.SHA256] = cp
	return nil
}

func (m *MemoryCheckpointStore) Get(_ context.Context, sha string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.blobs[sha]
	if !ok {
		return nil, ErrCheckpointNotFound
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, nil
}

// SandboxCoordinator implements AG-13 & AG-14:
//   - Warm-pause reuse between consecutive turns on the same healthy node
//   - Cold-replacement onto a different online node from the latest SHA-256 checkpoint when a node dies
//   - 4-step fenced stopping (BeginStop -> Destroy -> ConfirmStopped -> FinishStop)
//   - Monotonic generation fencing so a resurrected stale node cannot publish results.
type SandboxCoordinator struct {
	mu          sync.Mutex
	leases      map[string]*SandboxLease
	warmWindow  time.Duration
	now         func() time.Time
	checkpoints CheckpointBlobStore
	compute     ComputeProvider
}

// NewSandboxCoordinator creates a SandboxCoordinator.
func NewSandboxCoordinator(warmWindow time.Duration, checkpoints CheckpointBlobStore, compute ComputeProvider) *SandboxCoordinator {
	if warmWindow <= 0 {
		warmWindow = 5 * time.Minute
	}
	return &SandboxCoordinator{
		leases:      map[string]*SandboxLease{},
		warmWindow:  warmWindow,
		now:         time.Now,
		checkpoints: checkpoints,
		compute:     compute,
	}
}

// ClaimOrReplace claims a session on targetNodeID.
//   - If a warm-paused container is still valid on targetNodeID and nodeAlive(cur.NodeID) is true,
//     reuses it without cold start (same container, generation incremented).
//   - If the prior node died or warm window expired, bumps Generation and marks ColdReplaced=true
//     so the new node restores from lease.Checkpoint.
func (c *SandboxCoordinator) ClaimOrReplace(sessionID, targetNodeID, newContainerID string, nodeAlive func(nodeID string) bool) (SandboxLease, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now().UTC()

	cur, ok := c.leases[sessionID]
	if !ok {
		lease := &SandboxLease{
			SessionID:   sessionID,
			NodeID:      targetNodeID,
			ContainerID: newContainerID,
			Generation:  1,
			Phase:       SandboxPhaseRunning,
			UpdatedAt:   now,
		}
		c.leases[sessionID] = lease
		return *lease, nil
	}
	if cur.Phase == SandboxPhaseStopping {
		return SandboxLease{}, ErrSandboxStopping
	}

	// Warm-pause hit on the same live node within warm window.
	if cur.Phase == SandboxPhaseWarm && cur.NodeID == targetNodeID &&
		(nodeAlive == nil || nodeAlive(cur.NodeID)) && now.Before(cur.WarmUntil) {
		cur.Generation++
		cur.Phase = SandboxPhaseRunning
		cur.ColdReplaced = false
		cur.UpdatedAt = now
		return *cur, nil
	}

	// Cold replacement onto targetNodeID (bumps generation so old node is fenced out!).
	cur.Generation++
	cur.NodeID = targetNodeID
	cur.ContainerID = newContainerID
	cur.Phase = SandboxPhaseRunning
	cur.ColdReplaced = true
	cur.UpdatedAt = now
	return *cur, nil
}

// CommitTurnCheckpoint fences on (sessionID, generation), stores the checkpoint,
// and transitions the sandbox to warm_paused for warmWindow (AG-13 + AG-14).
// A stale/resurrected node with an older generation is rejected with ErrSandboxStaleGeneration.
func (c *SandboxCoordinator) CommitTurnCheckpoint(ctx context.Context, sessionID string, generation int64, ref CheckpointRef, archive []byte) error {
	c.mu.Lock()
	cur, ok := c.leases[sessionID]
	if !ok || cur.Generation != generation || cur.Phase != SandboxPhaseRunning {
		c.mu.Unlock()
		return ErrSandboxStaleGeneration
	}
	c.mu.Unlock()

	if c.checkpoints != nil && len(archive) > 0 {
		if err := c.checkpoints.Put(ctx, ref, archive); err != nil {
			return err
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok = c.leases[sessionID]
	if !ok || cur.Generation != generation || cur.Phase != SandboxPhaseRunning {
		return ErrSandboxStaleGeneration
	}
	now := c.now().UTC()
	cp := ref
	cur.Checkpoint = &cp
	cur.Phase = SandboxPhaseWarm
	cur.WarmUntil = now.Add(c.warmWindow)
	cur.UpdatedAt = now
	return nil
}

// CanPublishResult verifies that (sessionID, generation) is still the live
// owner. Any resurrected node from a superseded generation is refused (AG-14).
func (c *SandboxCoordinator) CanPublishResult(sessionID string, generation int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok := c.leases[sessionID]
	if !ok || cur.Generation != generation || cur.Phase == SandboxPhaseStopping || cur.Phase == SandboxPhaseStopped {
		return ErrSandboxStaleGeneration
	}
	return nil
}

// FencedStop executes the 4-step fenced stopping sequence (AG-14):
// 1. BeginStop (marks stopping + bumps generation so old owner is immediately fenced)
// 2. Destroy compute on provider
// 3. Verify compute removal (Exists == false) -> ConfirmStopped
// 4. FinishStop (phase = stopped)
func (c *SandboxCoordinator) FencedStop(ctx context.Context, sessionID string) error {
	// Step 1: BeginStop
	c.mu.Lock()
	cur, ok := c.leases[sessionID]
	if !ok {
		c.mu.Unlock()
		return nil
	}
	cur.Generation++
	stopGen := cur.Generation
	cur.Phase = SandboxPhaseStopping
	nodeID, containerID := cur.NodeID, cur.ContainerID
	cur.UpdatedAt = c.now().UTC()
	c.mu.Unlock()

	// Step 2 & 3: Destroy compute and confirm provider removal.
	if c.compute != nil && containerID != "" {
		if err := c.compute.Destroy(ctx, nodeID, containerID); err != nil {
			return fmt.Errorf("fenced stop destroy: %w", err)
		}
		alive, err := c.compute.Exists(ctx, nodeID, containerID)
		if err != nil {
			return fmt.Errorf("fenced stop verify: %w", err)
		}
		if alive {
			return errors.New("fenced stop: compute provider did not confirm container removal")
		}
	}

	// Step 4: FinishStop (only if stopGen still owns the lease).
	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok = c.leases[sessionID]
	if !ok || cur.Generation != stopGen {
		return ErrSandboxStaleGeneration
	}
	cur.Phase = SandboxPhaseStopped
	cur.ContainerID = ""
	cur.UpdatedAt = c.now().UTC()
	return nil
}

// Lease returns a copy of the current lease for sessionID.
func (c *SandboxCoordinator) Lease(sessionID string) (SandboxLease, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok := c.leases[sessionID]
	if !ok {
		return SandboxLease{}, false
	}
	return *cur, true
}
