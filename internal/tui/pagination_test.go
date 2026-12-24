package tui

import "testing"

func TestCalcPagination(t *testing.T) {
	tests := []struct {
		name           string
		totalLines     int
		viewportHeight int
		yOffset        int
		want           PageInfo
	}{
		{
			name:           "empty buffer",
			totalLines:     0,
			viewportHeight: 20,
			yOffset:        0,
			want:           PageInfo{Current: 1, Total: 1},
		},
		{
			name:           "zero viewport height",
			totalLines:     50,
			viewportHeight: 0,
			yOffset:        0,
			want:           PageInfo{Current: 1, Total: 1},
		},
		{
			name:           "fits on single page",
			totalLines:     10,
			viewportHeight: 20,
			yOffset:        0,
			want:           PageInfo{Current: 1, Total: 1},
		},
		{
			name:           "exact two pages top",
			totalLines:     20,
			viewportHeight: 10,
			yOffset:        0,
			want:           PageInfo{Current: 1, Total: 2},
		},
		{
			name:           "exact two pages bottom",
			totalLines:     20,
			viewportHeight: 10,
			yOffset:        10,
			want:           PageInfo{Current: 2, Total: 2},
		},
		{
			name:           "partial last page top",
			totalLines:     25,
			viewportHeight: 10,
			yOffset:        0,
			want:           PageInfo{Current: 1, Total: 3},
		},
		{
			name:           "partial last page middle",
			totalLines:     25,
			viewportHeight: 10,
			yOffset:        10,
			want:           PageInfo{Current: 2, Total: 3},
		},
		{
			name:           "partial last page bottom reaches last page",
			totalLines:     25,
			viewportHeight: 10,
			yOffset:        15,
			want:           PageInfo{Current: 3, Total: 3},
		},
		{
			name:           "negative yOffset clamped to page 1",
			totalLines:     30,
			viewportHeight: 10,
			yOffset:        -5,
			want:           PageInfo{Current: 1, Total: 3},
		},
		{
			name:           "overshoot yOffset clamped to last page",
			totalLines:     30,
			viewportHeight: 10,
			yOffset:        999,
			want:           PageInfo{Current: 3, Total: 3},
		},
		{
			name:           "resize smaller increases total pages",
			totalLines:     25,
			viewportHeight: 5,
			yOffset:        10,
			want:           PageInfo{Current: 3, Total: 5},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CalcPagination(tc.totalLines, tc.viewportHeight, tc.yOffset)
			if got != tc.want {
				t.Fatalf("CalcPagination(%d, %d, %d) = %+v, want %+v",
					tc.totalLines, tc.viewportHeight, tc.yOffset, got, tc.want)
			}
		})
	}
}

func TestFormatPage(t *testing.T) {
	got := FormatPage(PageInfo{Current: 2, Total: 5})
	if got != "Página 2/5" {
		t.Fatalf("FormatPage = %q, want %q", got, "Página 2/5")
	}
}
