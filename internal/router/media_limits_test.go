package router

import "testing"

func TestValidateAttachments(t *testing.T) {
	ok := []MediaAttachmentMeta{
		{Name: "clip.mov", ContentType: "video/quicktime", SizeBytes: 90 * 1024 * 1024},
		{Name: "voice.mp3", ContentType: "audio/mpeg", SizeBytes: 100 * 1024 * 1024},
	}
	if err := ValidateAttachments(ok); err != nil {
		t.Fatalf("expected valid: %v", err)
	}
	if err := ValidateAttachments([]MediaAttachmentMeta{{Name: "huge.mov", SizeBytes: MaxMediaFileBytes + 1}}); err == nil {
		t.Fatal("expected single-file limit error")
	}
	many := make([]MediaAttachmentMeta, MaxMediaFilesPerMessage+1)
	if err := ValidateAttachments(many); err == nil {
		t.Fatal("expected count limit error")
	}
	overTotal := []MediaAttachmentMeta{
		{Name: "a", SizeBytes: 100 * 1024 * 1024},
		{Name: "b", SizeBytes: 100 * 1024 * 1024},
		{Name: "c", SizeBytes: 60 * 1024 * 1024},
	}
	if err := ValidateAttachments(overTotal); err == nil {
		t.Fatal("expected total message limit error")
	}
}
