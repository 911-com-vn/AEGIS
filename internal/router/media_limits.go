package router

import "fmt"

// F17-Δ5 #18: Raw Media / Multimodal Attachment Pass-Through Limits.
// Validates size and count only; never decodes, transcribes, or rejects
// raw/damaged recordings during import (mirrors OpenBot).

const (
	MaxMediaFileBytes       int64 = 100 * 1024 * 1024 // 100 MiB
	MaxMediaMessageBytes    int64 = 250 * 1024 * 1024 // 250 MiB
	MaxMediaFilesPerMessage       = 10
)

type MediaAttachmentMeta struct {
	Name         string `json:"name"`
	ContentType  string `json:"content_type,omitempty"`
	SizeBytes    int64  `json:"size_bytes"`
	SampleBase64 string `json:"sample_base64,omitempty"`
}

func ValidateAttachments(files []MediaAttachmentMeta) error {
	if len(files) > MaxMediaFilesPerMessage {
		return fmt.Errorf("too many attachments: %d > max %d", len(files), MaxMediaFilesPerMessage)
	}
	var total int64
	for _, f := range files {
		if f.SizeBytes < 0 {
			return fmt.Errorf("invalid attachment size for %q", f.Name)
		}
		if f.SizeBytes > MaxMediaFileBytes {
			return fmt.Errorf("attachment %q exceeds 100 MiB limit (%d bytes)", f.Name, f.SizeBytes)
		}
		total += f.SizeBytes
		if total > MaxMediaMessageBytes {
			return fmt.Errorf("total attachments exceed 250 MiB limit (%d bytes)", total)
		}
	}
	return nil
}
