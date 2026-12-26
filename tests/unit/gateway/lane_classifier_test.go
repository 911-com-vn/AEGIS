package gateway

import (
	"testing"

	"github.com/aegis/aegis/internal/router"
)

// Prompts are written the way people write them: a classifier that only works
// on a list of its own keywords is not a classifier.
func TestClassifyLane(t *testing.T) {
	for prompt, want := range map[string]router.Lane{
		"Hello, what is AEGIS?":                            router.LaneFast,
		"Explain how the gateway dispatches runs.":         router.LaneFast,
		"Find the ticket for issue #1234.":                 router.LaneFast,
		"a poem about nothing in particular":               router.LaneFast,
		"Viết một bài thơ về mùa thu":                      router.LaneFast,
		"Đề xuất vài tên cho dự án":                        router.LaneFast,
		"What is a prefix tree, and who is the president?": router.LaneFast, // "fix", "pr" inside words
		"": router.LaneFast,

		"Xuất báo cáo doanh thu tháng 9":                router.LaneOps,
		"Tổng hợp chấm công của phòng kế toán":          router.LaneOps,
		"Show me the weekly KPI dashboard":              router.LaneOps,
		"Generate a SQL query for orders over $100":     router.LaneOps,
		"Đối soát công nợ với nhà cung cấp trong quý 3": router.LaneOps,

		"Fix the login redirect":                             router.LaneSlow,
		"Sửa lỗi đăng nhập":                                  router.LaneSlow,
		"Look at src/Modules/Crm/SalesRepPerformance.cs":     router.LaneSlow,
		"Why does main.go panic?":                            router.LaneSlow,
		"Open a PR for the authentication bypass in the API": router.LaneSlow,
		"Fix the revenue report":                             router.LaneSlow, // both lanes match
	} {
		if got := router.ClassifyLane(prompt, router.LaneKeywords()); got != want {
			t.Errorf("ClassifyLane(%q): got %q want %q", prompt, got, want)
		}
	}
}
