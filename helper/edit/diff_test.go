package edit

import (
	"reflect"
	"strings"
	"testing"
)

func f(s string) []string { return strings.Fields(s) }

func TestChangedRangesInsertModifyDelete(t *testing.T) {
	got := ChangedRanges(f("a b c d"), f("a B c x d"))
	want := []LineRange{{2, 2}, {4, 4}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("modify/insert: got %v want %v", got, want)
	}
	// Ruling E: deleting c (between new lines 2 and 3) maps to {3,3}.
	got = ChangedRanges(f("a b c d"), f("a b d"))
	if want := []LineRange{{3, 3}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("delete: got %v want %v", got, want)
	}
	// deletion at end of file -> last line of new text
	got = ChangedRanges(f("a b c"), f("a b"))
	if want := []LineRange{{2, 2}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("delete at end: got %v want %v", got, want)
	}
	if got := ChangedRanges(f("a b"), nil); len(got) != 0 {
		t.Fatalf("empty new: got %v", got)
	}
	if got := ChangedRanges(f("a b"), f("a b")); len(got) != 0 {
		t.Fatalf("identical: got %v", got)
	}
}

func TestChangedRangesMergeAdjacent(t *testing.T) {
	got := ChangedRanges(f("a b c d e"), f("a X Y Z e"))
	if want := []LineRange{{2, 4}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestChangedRangesAllNew(t *testing.T) {
	got := ChangedRanges(nil, f("a b"))
	if want := []LineRange{{1, 2}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
