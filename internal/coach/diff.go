package coach

import (
	"fmt"
	"strings"
)

// diffContext is the number of unchanged lines shown around each change.
const diffContext = 3

// maxDiffCells bounds the line-matching table. Past it the changed middle is
// shown as one removal and one addition, which is still a correct diff.
const maxDiffCells = 4_000_000

type diffOp struct {
	kind byte // ' ', '-' or '+'
	text string
}

// unifiedDiff is a unified diff from a to b, labelled from and to. It is
// empty when the two are equal.
func unifiedDiff(from, to string, a, b []byte) string {
	ops := lineOps(splitLines(string(a)), splitLines(string(b)))
	var changes []int
	for i, op := range ops {
		if op.kind != ' ' {
			changes = append(changes, i)
		}
	}
	if len(changes) == 0 {
		return ""
	}
	var w strings.Builder
	fmt.Fprintf(&w, "--- %s\n+++ %s\n", from, to)
	for i := 0; i < len(changes); {
		j := i
		for j+1 < len(changes) && changes[j+1]-changes[j] <= 2*diffContext+1 {
			j++
		}
		start := max(0, changes[i]-diffContext)
		end := min(len(ops), changes[j]+diffContext+1)
		writeHunk(&w, ops, start, end)
		i = j + 1
	}
	return w.String()
}

func writeHunk(w *strings.Builder, ops []diffOp, start, end int) {
	aBefore, bBefore := 0, 0
	for _, op := range ops[:start] {
		if op.kind != '+' {
			aBefore++
		}
		if op.kind != '-' {
			bBefore++
		}
	}
	aCount, bCount := 0, 0
	for _, op := range ops[start:end] {
		if op.kind != '+' {
			aCount++
		}
		if op.kind != '-' {
			bCount++
		}
	}
	fmt.Fprintf(w, "@@ -%d,%d +%d,%d @@\n", hunkStart(aBefore, aCount), aCount, hunkStart(bBefore, bCount), bCount)
	for _, op := range ops[start:end] {
		w.WriteByte(op.kind)
		w.WriteString(op.text)
		if !strings.HasSuffix(op.text, "\n") {
			w.WriteString("\n\\ No newline at end of file\n")
		}
	}
}

// hunkStart follows the unified format: an empty range names the line
// before it.
func hunkStart(before, count int) int {
	if count == 0 {
		return before
	}
	return before + 1
}

// splitLines keeps each line's terminator, so a missing final newline shows.
func splitLines(s string) []string {
	var out []string
	for s != "" {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			out = append(out, s)
			break
		}
		out = append(out, s[:i+1])
		s = s[i+1:]
	}
	return out
}

// lineOps matches the common prefix and suffix directly and the middle by
// longest common subsequence.
func lineOps(x, y []string) []diffOp {
	p := 0
	for p < len(x) && p < len(y) && x[p] == y[p] {
		p++
	}
	s := 0
	for s < len(x)-p && s < len(y)-p && x[len(x)-1-s] == y[len(y)-1-s] {
		s++
	}
	var ops []diffOp
	for _, l := range x[:p] {
		ops = append(ops, diffOp{' ', l})
	}
	ops = append(ops, middleOps(x[p:len(x)-s], y[p:len(y)-s])...)
	for _, l := range x[len(x)-s:] {
		ops = append(ops, diffOp{' ', l})
	}
	return ops
}

func middleOps(x, y []string) []diffOp {
	var ops []diffOp
	if len(x)*len(y) > maxDiffCells {
		for _, l := range x {
			ops = append(ops, diffOp{'-', l})
		}
		for _, l := range y {
			ops = append(ops, diffOp{'+', l})
		}
		return ops
	}
	// lcs[i][j] is the common subsequence length of x[i:] and y[j:].
	lcs := make([][]int, len(x)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(x) || j < len(y) {
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			ops = append(ops, diffOp{' ', x[i]})
			i++
			j++
		case i < len(x) && (j == len(y) || lcs[i+1][j] >= lcs[i][j+1]):
			ops = append(ops, diffOp{'-', x[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', y[j]})
			j++
		}
	}
	return ops
}
