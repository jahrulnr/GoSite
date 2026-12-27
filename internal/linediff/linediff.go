// Package linediff shows how two versions of a small text file differ.
package linediff

import (
	"fmt"
	"strings"
)

// Diff returns a compact line diff, or "" when nothing changed.
func Diff(before, after string) string {
	if before == after {
		return ""
	}
	a, b := splitLines(before), splitLines(after)
	// Configs are small; anything huge gets a whole-file replacement.
	if len(a)*len(b) > 4_000_000 {
		return fmt.Sprintf("@@ %d lines replaced by %d lines @@\n", len(a), len(b))
	}
	// lcs[i][j] is the common length of a[i:] and b[j:].
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	type line struct {
		op   byte
		text string
		num  int
	}
	var all []line
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			all = append(all, line{' ', a[i], j + 1})
			i, j = i+1, j+1
		case j >= len(b) || i < len(a) && lcs[i+1][j] >= lcs[i][j+1]:
			all = append(all, line{'-', a[i], j + 1})
			i++
		default:
			all = append(all, line{'+', b[j], j + 1})
			j++
		}
	}
	const context = 2
	keep := make([]bool, len(all))
	for n, l := range all {
		if l.op == ' ' {
			continue
		}
		for k := max(0, n-context); k <= min(len(all)-1, n+context); k++ {
			keep[k] = true
		}
	}
	var out strings.Builder
	for n, l := range all {
		if !keep[n] {
			continue
		}
		if n == 0 || !keep[n-1] {
			fmt.Fprintf(&out, "@@ line %d @@\n", l.num)
		}
		fmt.Fprintf(&out, "%c%s\n", l.op, l.text)
	}
	return out.String()
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}
