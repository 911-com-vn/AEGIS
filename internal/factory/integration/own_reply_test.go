package integration

import "testing"

func TestOwnReplyIsRecognisedOnlyWhenItEndsWithTheMarker(t *testing.T) {
	cases := map[string]bool{
		`{"comment":{"body":"done\n\n<!-- aegis:reply -->"}}`:                true,
		`{"type":"Comment","data":{"body":"done <!-- aegis:reply -->"}}`:     true,
		`{"comment":{"body":"> <!-- aegis:reply -->\n\nplease try again"}}`: false,
		`{"issue":{"body":"<!-- aegis:reply -->"}}`:                          false,
		`not json`: false,
	}
	for payload, want := range cases {
		if got := isOwnReply([]byte(payload)); got != want {
			t.Errorf("isOwnReply(%s) = %v, want %v", payload, got, want)
		}
	}
}
