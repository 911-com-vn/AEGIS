package router

import "fmt"

// F17-Δ10 #76: Chunked instance transfer manifest with free-space preflight.

type TransferManifest struct {
	Version    string `json:"version"`
	TotalBytes int64  `json:"total_bytes"`
	ChunkBytes int64  `json:"chunk_bytes"`
	ChunkCount int    `json:"chunk_count"`
}

func ValidateTransferSpace(m TransferManifest, freeBytes int64) error {
	// Require 20% headroom for temp extraction.
	needed := int64(float64(m.TotalBytes) * 1.2)
	if freeBytes < needed {
		return fmt.Errorf("insufficient disk space for transfer: need %d bytes, have %d", needed, freeBytes)
	}
	return nil
}
