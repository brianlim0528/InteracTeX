// Package edit provides line diffing, edit-block detection and guarded
// range replacement for .tex sources.
package edit

// LineRange is a 1-based inclusive range of lines.
type LineRange struct{ Start, End int }

// maxLCSCells bounds the LCS table (after trimming common prefix/suffix).
// Beyond it, the whole differing middle is reported as changed.
const maxLCSCells = 25_000_000

// ChangedRanges returns the line ranges of new that differ from old, using an
// LCS alignment. A pure deletion between new lines k-1 and k maps to {k,k}; a
// deletion at end of file maps to the last new line; empty new yields none.
// Adjacent ranges are merged.
func ChangedRanges(old, new []string) []LineRange {
	if len(new) == 0 {
		return nil
	}
	changed := make([]bool, len(new))
	mark := func(p int) {
		if p >= len(new) {
			p = len(new) - 1
		}
		changed[p] = true
	}

	pre := 0
	for pre < len(old) && pre < len(new) && old[pre] == new[pre] {
		pre++
	}
	suf := 0
	for suf < len(old)-pre && suf < len(new)-pre && old[len(old)-1-suf] == new[len(new)-1-suf] {
		suf++
	}
	o, n := old[pre:len(old)-suf], new[pre:len(new)-suf]

	switch {
	case len(o) == 0 && len(n) == 0:
	case len(o) == 0:
		for j := range n {
			mark(pre + j)
		}
	case len(n) == 0:
		mark(pre)
	case len(o)*len(n) > maxLCSCells:
		for j := range n {
			mark(pre + j)
		}
	default:
		// dp[i][j] = LCS length of o[i:], n[j:]
		w := len(n) + 1
		dp := make([]uint16, (len(o)+1)*w)
		for i := len(o) - 1; i >= 0; i-- {
			for j := len(n) - 1; j >= 0; j-- {
				if o[i] == n[j] {
					dp[i*w+j] = dp[(i+1)*w+j+1] + 1
				} else if a, b := dp[(i+1)*w+j], dp[i*w+j+1]; a >= b {
					dp[i*w+j] = a
				} else {
					dp[i*w+j] = b
				}
			}
		}
		i, j := 0, 0
		for i < len(o) || j < len(n) {
			switch {
			case i < len(o) && j < len(n) && o[i] == n[j]:
				i++
				j++
			case j >= len(n) || (i < len(o) && dp[(i+1)*w+j] >= dp[i*w+j+1]):
				mark(pre + j) // old line deleted before new line pre+j
				i++
			default:
				mark(pre + j)
				j++
			}
		}
	}

	var out []LineRange
	for k := 0; k < len(changed); k++ {
		if !changed[k] {
			continue
		}
		s := k
		for k+1 < len(changed) && changed[k+1] {
			k++
		}
		out = append(out, LineRange{s + 1, k + 1})
	}
	return out
}
