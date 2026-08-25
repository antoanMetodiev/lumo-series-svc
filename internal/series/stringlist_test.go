package series

import (
	"reflect"
	"testing"
)

func strp(s string) *string { return &s }

// --- decodeStringList — mirrors StringListConverter.convertToEntityAttribute
// (used for Episode.videoURLs) ---

func TestDecodeStringList_Nil(t *testing.T) {
	got := decodeStringList(nil)
	if !reflect.DeepEqual(got, []string{}) {
		t.Errorf("decodeStringList(nil) = %#v, want empty slice", got)
	}
}

func TestDecodeStringList_EmptyString(t *testing.T) {
	got := decodeStringList(strp(""))
	if !reflect.DeepEqual(got, []string{}) {
		t.Errorf("decodeStringList(\"\") = %#v, want empty slice", got)
	}
}

func TestDecodeStringList_EmptyBraces(t *testing.T) {
	got := decodeStringList(strp("{}"))
	if !reflect.DeepEqual(got, []string{}) {
		t.Errorf("decodeStringList(\"{}\") = %#v, want empty slice", got)
	}
}

func TestDecodeStringList_SingleItem(t *testing.T) {
	got := decodeStringList(strp("{https://youtube.com/watch?v=abc}"))
	want := []string{"https://youtube.com/watch?v=abc"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decodeStringList() = %#v, want %#v", got, want)
	}
}

func TestDecodeStringList_MultipleItems(t *testing.T) {
	got := decodeStringList(strp("{a,b,c}"))
	want := []string{"a", "b", "c"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decodeStringList() = %#v, want %#v", got, want)
	}
}

// TestDecodeStringList_NoEscaping_CommaSplitsMidValue documents the Java
// converter's own limitation (no escaping): a comma inside an individual
// value (e.g. a URL query string with multiple params) splits into extra
// elements. Preserved exactly, not "fixed" — existing DB rows already rely
// on it behaving this way.
func TestDecodeStringList_NoEscaping_CommaSplitsMidValue(t *testing.T) {
	got := decodeStringList(strp("{https://x.com?a=1,b=2}"))
	want := []string{"https://x.com?a=1", "b=2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decodeStringList() = %#v, want %#v (matching the Java converter's lack of escaping)", got, want)
	}
}

func TestDecodeStringList_BracesOnlyAtEnds(t *testing.T) {
	// Replacer strips every '{' and '}' anywhere in the string, not just the
	// outermost pair — mirrors the Java converter's dbData.replaceAll("[{}]", "").
	got := decodeStringList(strp("{a,{b},c}"))
	want := []string{"a", "b", "c"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decodeStringList() = %#v, want %#v", got, want)
	}
}

// --- encodeStringList — mirrors StringListConverter.convertToDatabaseColumn ---

func TestEncodeStringList_Nil(t *testing.T) {
	if got := encodeStringList(nil); got != "{}" {
		t.Errorf("encodeStringList(nil) = %q, want \"{}\"", got)
	}
}

func TestEncodeStringList_Empty(t *testing.T) {
	if got := encodeStringList([]string{}); got != "{}" {
		t.Errorf("encodeStringList([]) = %q, want \"{}\"", got)
	}
}

func TestEncodeStringList_SingleItem(t *testing.T) {
	got := encodeStringList([]string{"https://youtube.com/watch?v=abc"})
	want := "{https://youtube.com/watch?v=abc}"
	if got != want {
		t.Errorf("encodeStringList() = %q, want %q", got, want)
	}
}

func TestEncodeStringList_MultipleItems(t *testing.T) {
	got := encodeStringList([]string{"a", "b", "c"})
	want := "{a,b,c}"
	if got != want {
		t.Errorf("encodeStringList() = %q, want %q", got, want)
	}
}

// TestStringList_RoundTrip checks encode->decode gets back the original
// list for values that don't themselves contain commas (the case the
// format actually supports losslessly).
func TestStringList_RoundTrip(t *testing.T) {
	cases := [][]string{
		{},
		{"single"},
		{"a", "b", "c"},
		{"https://www.youtube.com/watch?v=abcDEF123"},
	}

	for _, original := range cases {
		encoded := encodeStringList(original)
		decoded := decodeStringList(&encoded)

		want := original
		if len(want) == 0 {
			want = []string{}
		}
		if !reflect.DeepEqual(decoded, want) {
			t.Errorf("round-trip(%#v) = %#v via encoded %q, want %#v", original, decoded, encoded, want)
		}
	}
}
