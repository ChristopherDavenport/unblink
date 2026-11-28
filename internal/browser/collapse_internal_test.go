package browser

import "testing"

func TestRenderCollapsedRule(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after int
		want          bool
	}{
		{"hydration crash: a 9 KB page becomes an apology", 9149, 140, true},
		{"body wiped", 4500, 0, true},
		{"client shell: nothing was there to lose", 40, 0, false},
		{"just under the floor", collapseMinBefore - 1, 0, false},
		{"at the floor", collapseMinBefore, 0, true},
		{"route change to a shorter view", 4500, 600, false},
		{"paginated table keeps a tenth", 20000, 2000, false},
		{"under a tenth but a page's worth of text", 20000, 1999, false},
		{"status page swaps its history for a summary", 15448, 941, false},
		{"error shell in a large page", 46589, 96, true},
		{"just under the ceiling and a tenth", 20000, collapseMaxAfter - 1, true},
		{"at the ceiling", 20000, collapseMaxAfter, false},
		{"under the ceiling but over a tenth", 4000, collapseMaxAfter - 1, false},
		{"just under a tenth and the ceiling", 5000, 499, true},
		{"at a tenth, under the ceiling", 5000, 500, false},
		{"the render added content", 3000, 9000, false},
		{"unchanged", 3000, 3000, false},
	} {
		if got := renderCollapsed(tc.before, tc.after); got != tc.want {
			t.Errorf("%s: renderCollapsed(%d, %d) = %v, want %v", tc.name, tc.before, tc.after, got, tc.want)
		}
	}
}
