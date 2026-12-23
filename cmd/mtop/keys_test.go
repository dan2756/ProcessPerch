package main

import (
	"io"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParseKeys(t *testing.T) {
	tests := []struct {
		in   string
		want []key
	}{
		{"j", []key{{kind: keyRune, r: 'j'}}},
		{"\x1b[A\x1b[B", []key{{kind: keyUp}, {kind: keyDown}}},
		{"\x1bOA", []key{{kind: keyUp}}}, // application cursor mode
		{"\x1b[5~\x1b[6~", []key{{kind: keyPageUp}, {kind: keyPageDown}}},
		{"\x1b[H\x1b[4~", []key{{kind: keyHome}, {kind: keyEnd}}},
		{"\x1b", []key{{kind: keyEsc}}},
		{"\x1bx", nil}, // Option-x: not Escape, then x
		{"\x1bX", nil}, // Option-X
		{"\x1bé", nil}, // Option plus a multibyte rune
		{"\x1b\x1b[A", []key{{kind: keyEsc}, {kind: keyUp}}},
		{"\r", []key{{kind: keyEnter}}},
		{"\x7f", []key{{kind: keyBackspace}}},
		{"\x03", []key{{kind: keyCtrlC}}},
		{"\x1b[1;5C", nil}, // ctrl-right: recognised and ignored
		{"é", []key{{kind: keyRune, r: 'é'}}},
		{"\x1b[", nil}, // truncated
		{"q\x01x", []key{{kind: keyRune, r: 'q'}, {kind: keyRune, r: 'x'}}},
	}
	for _, tt := range tests {
		if got := parseKeys([]byte(tt.in)); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("parseKeys(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
}

func TestReadKeys(t *testing.T) {
	keys := make(chan key, 8)
	readKeys(strings.NewReader("jk"), keys)
	var got []rune
	for k := range keys {
		got = append(got, k.r)
	}
	if string(got) != "jk" {
		t.Errorf("readKeys = %q", string(got))
	}
}

// oneByteReader returns its input one byte per Read, the way a short read
// or a paste that fills the 256-byte buffer can split a rune.
type oneByteReader struct{ b []byte }

func (r *oneByteReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.b[0]
	r.b = r.b[1:]
	return 1, nil
}

func TestReadKeysSplitRune(t *testing.T) {
	// é is 2 bytes, 漢 is 3, 🚀 is 4. One byte at a time must not turn them
	// into replacement characters in the filter.
	in := "é漢🚀j"
	keys := make(chan key, 8)
	readKeys(&oneByteReader{b: []byte(in)}, keys)
	var got []rune
	for k := range keys {
		if k.kind != keyRune {
			t.Fatalf("kind %v rune %q", k.kind, k.r)
		}
		got = append(got, k.r)
	}
	if string(got) != in {
		t.Errorf("readKeys = %q, want %q", string(got), in)
	}
}

func TestReadKeysDanglingUTF8(t *testing.T) {
	keys := make(chan key, 4)
	readKeys(&oneByteReader{b: []byte{'q', 0xE6}}, keys)
	var got []key
	for k := range keys {
		got = append(got, k)
	}
	if len(got) != 2 || got[0].r != 'q' || got[1].kind != keyRune || got[1].r != utf8.RuneError {
		t.Fatalf("got %+v", got)
	}
}

// splitReader returns its input in the given chunks, so a CSI sequence can
// land half in one Read and half in the next.
type splitReader struct{ parts [][]byte }

func (r *splitReader) Read(p []byte) (int, error) {
	if len(r.parts) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.parts[0])
	if n < len(r.parts[0]) {
		r.parts[0] = r.parts[0][n:]
		return n, nil
	}
	r.parts = r.parts[1:]
	return n, nil
}

func collectKeys(r io.Reader) []key {
	keys := make(chan key, 16)
	readKeys(r, keys)
	var got []key
	for k := range keys {
		got = append(got, k)
	}
	return got
}

func TestReadKeysSplitEscape(t *testing.T) {
	tests := []struct {
		name  string
		parts [][]byte
		want  []key
	}{
		{"csi after intro", [][]byte{[]byte("\x1b["), []byte("A")}, []key{{kind: keyUp}}},
		{"csi after param", [][]byte{[]byte("\x1b[6"), []byte("~")}, []key{{kind: keyPageDown}}},
		{"ss3 after intro", [][]byte{[]byte("\x1bO"), []byte("A")}, []key{{kind: keyUp}}},
		{"csi then rune", [][]byte{[]byte("j\x1b["), []byte("B")}, []key{{kind: keyRune, r: 'j'}, {kind: keyDown}}},
		{"truncated at eof", [][]byte{[]byte("\x1b[")}, nil},
		{"lone escape", [][]byte{[]byte("\x1b")}, []key{{kind: keyEsc}}},
	}
	for _, tt := range tests {
		got := collectKeys(&splitReader{parts: tt.parts})
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: got %+v, want %+v", tt.name, got, tt.want)
		}
	}
}
