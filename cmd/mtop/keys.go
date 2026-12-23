package main

import (
	"io"
	"unicode/utf8"
)

type keyKind int

const (
	keyRune keyKind = iota
	keyUp
	keyDown
	keyPageUp
	keyPageDown
	keyHome
	keyEnd
	keyEnter
	keyEsc
	keyBackspace
	keyCtrlC
)

type key struct {
	kind keyKind
	r    rune // set for keyRune
}

// readKeys decodes key presses from r until it fails, then closes keys.
func readKeys(r io.Reader, keys chan<- key) {
	defer close(keys)
	buf := make([]byte, 256)
	var pending []byte
	for {
		n, err := r.Read(buf)
		pending = append(pending, buf[:n]...)
		emit := pending
		// A multibyte rune can arrive split (a paste fills this buffer, or
		// Read returns a short count). Hold the incomplete tail until the
		// rest shows up; decoding it now would turn one character into
		// several replacement runes. A lone ESC is a complete byte, so it
		// is still delivered as Escape.
		if err == nil {
			if s := incompleteUTF8Suffix(pending); s > 0 {
				emit = pending[:len(pending)-s]
			}
			// CSI and SS3 sequences can split the same way. parseKeys drops
			// a truncated sequence, so ESC [ then A would type "A" instead
			// of moving up. Hold ESC [ or ESC O until the final byte.
			if s := incompleteEscSuffix(emit); s > 0 {
				emit = emit[:len(emit)-s]
			}
		}
		for _, k := range parseKeys(emit) {
			keys <- k
		}
		pending = pending[len(emit):]
		if err != nil {
			return
		}
	}
}

// incompleteUTF8Suffix is the length of a trailing partial UTF-8 sequence,
// or 0 when b ends on a character boundary (including invalid bytes, which
// decode as a single replacement rune).
func incompleteUTF8Suffix(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	i := len(b) - 1
	for i >= 0 && len(b)-i < utf8.UTFMax && !utf8.RuneStart(b[i]) {
		i--
	}
	if i < 0 || utf8.FullRune(b[i:]) {
		return 0
	}
	return len(b) - i
}

// incompleteEscSuffix is the length of a trailing CSI or SS3 sequence that
// has started but has no final byte yet. A lone ESC is not held: it is the
// Escape key itself.
func incompleteEscSuffix(b []byte) int {
	i := -1
	for j := len(b) - 1; j >= 0; j-- {
		if b[j] == 0x1b {
			i = j
			break
		}
	}
	if i < 0 || i == len(b)-1 {
		return 0
	}
	seq := b[i:]
	switch seq[1] {
	case '[':
		for k := 2; k < len(seq); k++ {
			if seq[k] >= 0x40 && seq[k] <= 0x7e {
				return 0
			}
		}
		return len(seq)
	case 'O':
		if len(seq) < 3 {
			return len(seq)
		}
	}
	return 0
}

// parseKeys decodes one read's worth of raw terminal input. Terminals send
// an escape sequence in a single write, so a lone ESC byte at the end of a
// read is the Escape key itself. ESC followed by an ordinary character is
// Alt (Option on macOS): Option-x arrives as ESC x, and treating that as
// Escape and then x would SIGTERM the selected app.
func parseKeys(b []byte) []key {
	var keys []key
	for len(b) > 0 {
		c := b[0]
		switch {
		case c == 0x1b && len(b) > 1 && (b[1] == '[' || b[1] == 'O'):
			// CSI or SS3: parameter bytes, then a final byte in 0x40-0x7e.
			i := 2
			for i < len(b) && (b[i] < 0x40 || b[i] > 0x7e) {
				i++
			}
			if i == len(b) {
				return keys // truncated sequence; drop it
			}
			if k, ok := csiKeys[string(b[2:i+1])]; ok {
				keys = append(keys, key{kind: k})
			}
			b = b[i+1:]
		case c == 0x1b && len(b) > 1 && b[1] != 0x1b:
			_, size := utf8.DecodeRune(b[1:])
			if size <= 0 {
				size = 1
			}
			b = b[1+size:]
		case c == 0x1b:
			keys = append(keys, key{kind: keyEsc})
			b = b[1:]
		case c == '\r' || c == '\n':
			keys = append(keys, key{kind: keyEnter})
			b = b[1:]
		case c == 0x7f || c == 0x08:
			keys = append(keys, key{kind: keyBackspace})
			b = b[1:]
		case c == 0x03:
			keys = append(keys, key{kind: keyCtrlC})
			b = b[1:]
		case c < 0x20:
			b = b[1:] // other control keys are ignored
		default:
			r, size := utf8.DecodeRune(b)
			keys = append(keys, key{kind: keyRune, r: r})
			b = b[size:]
		}
	}
	return keys
}

var csiKeys = map[string]keyKind{
	"A":  keyUp,
	"B":  keyDown,
	"5~": keyPageUp,
	"6~": keyPageDown,
	"H":  keyHome,
	"1~": keyHome,
	"7~": keyHome,
	"F":  keyEnd,
	"4~": keyEnd,
	"8~": keyEnd,
}
