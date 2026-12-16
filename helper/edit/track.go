package edit

// MapRange follows r (1-based lines of old) into new. The result spans
// everything between the nearest unchanged lines around r, so lines
// inserted next to r or into it are included. touched reports whether the
// text of the range changed (moving without changing is not touched). A
// range whose lines were all deleted maps to {Start: k, End: k-1}, empty.
func MapRange(old, new []string, r LineRange) (out LineRange, touched bool) {
	if r.Start < 1 {
		r.Start = 1
	}
	if r.End > len(old) {
		r.End = len(old)
	}
	match := align(old, new) // old index -> new index, or -1

	lo := 0 // 0-based first new line of the result
	for i := r.Start - 2; i >= 0; i-- {
		if match[i] >= 0 {
			lo = match[i] + 1
			break
		}
	}
	hi := len(new) - 1 // 0-based last new line of the result
	for i := r.End; i < len(old); i++ {
		if match[i] >= 0 {
			hi = match[i] - 1
			break
		}
	}
	out = LineRange{lo + 1, hi + 1}
	if hi-lo != r.End-r.Start {
		return out, true
	}
	for k := 0; k <= hi-lo; k++ {
		if new[lo+k] != old[r.Start-1+k] {
			return out, true
		}
	}
	return out, false
}

// align matches old lines to new lines along a longest common subsequence
// (common prefix and suffix first; past maxLCSCells only those).
func align(old, new []string) []int {
	match := make([]int, len(old))
	for i := range match {
		match[i] = -1
	}
	pre := 0
	for pre < len(old) && pre < len(new) && old[pre] == new[pre] {
		match[pre] = pre
		pre++
	}
	suf := 0
	for suf < len(old)-pre && suf < len(new)-pre && old[len(old)-1-suf] == new[len(new)-1-suf] {
		match[len(old)-1-suf] = len(new) - 1 - suf
		suf++
	}
	o, n := old[pre:len(old)-suf], new[pre:len(new)-suf]
	if len(o) == 0 || len(n) == 0 || len(o)*len(n) > maxLCSCells {
		return match
	}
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
	for i, j := 0, 0; i < len(o) && j < len(n); {
		switch {
		case o[i] == n[j]:
			match[pre+i] = pre + j
			i++
			j++
		case dp[(i+1)*w+j] >= dp[i*w+j+1]:
			i++
		default:
			j++
		}
	}
	return match
}
