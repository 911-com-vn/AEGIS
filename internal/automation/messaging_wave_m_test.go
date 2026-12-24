package automation

import "testing"

func TestMessagingWaveM(t *testing.T) {
	chunks := ChunkMessageSafe("```go\nline1\nline2\nline3\n```\nafter", 20)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	mentions := ExtractMentionsOutsideCode("hi @Alice\n```\n@ignored\n```\nand @bob")
	if len(mentions) != 2 || mentions[0] != "alice" || mentions[1] != "bob" {
		t.Fatalf("unexpected mentions: %v", mentions)
	}
}
