package gh

import (
	"reflect"
	"testing"
)

func TestIsForkTag(t *testing.T) {
	cases := map[string]bool{
		"v0.250.0-fork.0":     true,
		"v0.250.0-fork.3":     true,
		"v0.250.0-fork.10":    true,
		"v1.8.2-fork.0":       true,
		"v0.250.0":            false,
		"v0.250.0-pre":        false,
		"v0.250.0-fork":       false,
		"v0.250.0-fork.":      false,
		"0.250.0-fork.0":      false, // missing leading v
		"v0.250.0-fork.0-rc1": false, // extra prerelease segment
		"v0.250.0-fork.0+abc": false, // build metadata banned (spec §6.2.1)
		"":                    false,
	}
	for tag, want := range cases {
		if got := IsForkTag(tag); got != want {
			t.Errorf("IsForkTag(%q) = %v; want %v", tag, got, want)
		}
	}
}

func TestParseSHA256SUMS_BinaryAndTextMode(t *testing.T) {
	// Mix binary-mode line (asterisk prefix) and text-mode line (two-space
	// separator). Also include CRLF on one line to confirm we strip it.
	in := []byte(
		"abc123def456abc123def456abc123def456abc123def456abc123def456abcd *Zed-Fork-1.8.2-fork.0-windows-x64.exe\n" +
			"f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f *another.exe\r\n",
	)
	want := map[string]string{
		"Zed-Fork-1.8.2-fork.0-windows-x64.exe": "abc123def456abc123def456abc123def456abc123def456abc123def456abcd",
		"another.exe":                           "f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f00f",
	}
	got, err := ParseSHA256SUMS(in)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestParseSHA256SUMS_TextMode(t *testing.T) {
	// text mode: no asterisk prefix, two-space separator.
	in := []byte("abc123def456abc123def456abc123def456abc123def456abc123def456abcd  textmode.exe\n")
	got, err := ParseSHA256SUMS(in)
	if err != nil {
		t.Fatal(err)
	}
	want := "abc123def456abc123def456abc123def456abc123def456abc123def456abcd"
	if got["textmode.exe"] != want {
		t.Errorf("got %v", got)
	}
}

func TestParseSHA256SUMS_LowercasesUppercaseHex(t *testing.T) {
	in := []byte("ABCDEFABCDEFABCDEFABCDEFABCDEFABCDEFABCDEFABCDEFABCDEFABCDEFABCD *mixed.exe\n")
	got, err := ParseSHA256SUMS(in)
	if err != nil {
		t.Fatal(err)
	}
	want := "abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcd"
	if got["mixed.exe"] != want {
		t.Errorf("expected lowercase, got %q", got["mixed.exe"])
	}
}

func TestParseSHA256SUMS_RejectsShortHex(t *testing.T) {
	if _, err := ParseSHA256SUMS([]byte("abcd *short.exe\n")); err == nil {
		t.Fatal("expected error on short hex")
	}
}

func TestParseSHA256SUMS_RejectsTooLongHex(t *testing.T) {
	// 65 hex chars — should fail the regex anchor.
	in := []byte("abc123def456abc123def456abc123def456abc123def456abc123def456abcde *toolong.exe\n")
	if _, err := ParseSHA256SUMS(in); err == nil {
		t.Fatal("expected error on >64-char hex")
	}
}

func TestParseSHA256SUMS_RejectsGarbage(t *testing.T) {
	if _, err := ParseSHA256SUMS([]byte("not a sha line at all\n")); err == nil {
		t.Fatal("expected error on garbage line")
	}
}

func TestParseSHA256SUMS_EmptyInputOK(t *testing.T) {
	got, err := ParseSHA256SUMS(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("expected empty map, got %v", got)
	}
}

func TestParseSHA256SUMS_BlankLinesSkipped(t *testing.T) {
	in := []byte("\n\nabc123def456abc123def456abc123def456abc123def456abc123def456abcd *only.exe\n\n")
	got, err := ParseSHA256SUMS(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["only.exe"] == "" {
		t.Errorf("blank lines should be skipped, got %v", got)
	}
}
