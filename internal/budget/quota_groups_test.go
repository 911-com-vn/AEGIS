package budget

import "testing"

func TestAgyQuotaGroupsAndMostConstrainedBucket(t *testing.T) {
	if g := AgyQuotaGroupForModel("gemini-4-neon"); g != AgyQuotaGemini {
		t.Fatalf("got %q want gemini", g)
	}
	if g := AgyQuotaGroupForModel("claude-opus-5-5"); g != AgyQuota3P {
		t.Fatalf("got %q want 3p", g)
	}
	if g := AgyQuotaGroupForModel("custom-xyz"); g != AgyQuotaAll {
		t.Fatalf("got %q want all", g)
	}

	worst := DeriveMostConstrainedWindow([]UsageWindow{
		{UsedPercent: 9, WindowDurationMins: 300},
		{UsedPercent: 58, WindowDurationMins: 10080},
		{UsedPercent: 0, WindowDurationMins: 300},
	})
	if worst == nil || worst.UsedPercent != 58 {
		t.Fatalf("expected 58, got %+v", worst)
	}
	if DeriveMostConstrainedWindow(nil) != nil {
		t.Fatal("expected nil for empty buckets")
	}
}
