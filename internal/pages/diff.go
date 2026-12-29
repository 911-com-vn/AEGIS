package pages

import (
	"fmt"
	"strings"
)

// DiffLine is one line of a diff. Op is " ", "-", "+", or "@" for lines left out.
type DiffLine struct {
	Op   string `json:"op"`
	Text string `json:"text"`
}

const (
	diffContext = 3
	// maxDiffCells bounds the memory of a diff. Two texts that differ in more
	// lines are shown as one removed and one added block.
	maxDiffCells = 4_000_000
)

// Diff compares two texts line by line.
func Diff(from, to string) []DiffLine {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	a, b := split(from), split(to)
	var all []DiffLine
	add := func(op string, lines []string) {
		for _, l := range lines {
			all = append(all, DiffLine{op, l})
		}
	}
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	add(" ", a[:head])
	x, y := a[head:len(a)-tail], b[head:len(b)-tail]
	if len(x)*len(y) > maxDiffCells {
		add("-", x)
		add("+", y)
	} else {
		// common[i][j] is the longest common subsequence of x[i:] and y[j:].
		w := len(y) + 1
		common := make([]int32, (len(x)+1)*w)
		for i := len(x) - 1; i >= 0; i-- {
			for j := len(y) - 1; j >= 0; j-- {
				if x[i] == y[j] {
					common[i*w+j] = common[(i+1)*w+j+1] + 1
				} else {
					common[i*w+j] = max(common[(i+1)*w+j], common[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(x) || j < len(y) {
			switch {
			case i < len(x) && j < len(y) && x[i] == y[j]:
				add(" ", x[i:i+1])
				i, j = i+1, j+1
			case j == len(y) || (i < len(x) && common[(i+1)*w+j] >= common[i*w+j+1]):
				add("-", x[i:i+1])
				i++
			default:
				add("+", y[j:j+1])
				j++
			}
		}
	}
	add(" ", a[len(a)-tail:])
	return fold(all)
}

// fold leaves out unchanged lines that are far from any change.
func fold(all []DiffLine) []DiffLine {
	keep := make([]bool, len(all))
	for i, l := range all {
		if l.Op != " " {
			for k := max(0, i-diffContext); k <= min(len(all)-1, i+diffContext); k++ {
				keep[k] = true
			}
		}
	}
	out := []DiffLine{}
	for i := 0; i < len(all); {
		if keep[i] {
			out = append(out, all[i])
			i++
			continue
		}
		n := 0
		for i < len(all) && !keep[i] {
			i, n = i+1, n+1
		}
		out = append(out, DiffLine{"@", fmt.Sprint(n)})
	}
	return out
}
