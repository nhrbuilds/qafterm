package qafterm

import (
	"bytes"
	"strconv"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
)

const (
	maxMetadataBytes = 1024
	maxClusterBytes  = 64
	maxCSIParam      = 4096
	maxCSIBytes      = 256
)

// outputFilter keeps only the controls needed for local display and input
// modes. In particular, display output never requests a reply on shell stdin.
type outputFilter struct {
	parser    *ansi.Parser
	buf       []byte
	textStart int
	utf8Bytes [utf8.UTFMax]byte
	utf8Len   int
	csiBytes  int
	csiDigits int
	csiBad    bool
}

func (f *outputFilter) filter(data []byte) []byte {
	if f.parser == nil {
		f.parser = ansi.NewParser()
		f.parser.SetDataSize(maxMetadataBytes + 1)
		f.parser.SetHandler(ansi.Handler{
			Print: f.print,
			Execute: func(b byte) {
				switch b {
				case '\a', '\b', '\t', '\n', '\v', '\f', '\r', 0x0e, 0x0f, 0x84, 0x85, 0x88, 0x8d, 0x8e, 0x8f:
					f.finishText()
					f.buf = append(f.buf, b)
					f.textStart = len(f.buf)
				}
			},
			HandleEsc: f.escape,
			HandleCsi: f.csi,
			HandleOsc: f.osc,
		})
	}
	f.buf = f.buf[:0]
	f.textStart = 0
	for _, b := range data {
		f.advance(b)
	}
	f.finishText()
	return f.buf
}

func (f *outputFilter) advance(b byte) {
	if f.utf8Len > 0 {
		if b&0xc0 == 0x80 {
			f.utf8Bytes[f.utf8Len] = b
			f.utf8Len++
			pending := f.utf8Bytes[:f.utf8Len]
			if utf8.FullRune(pending) {
				r, _ := utf8.DecodeRune(pending)
				f.print(r)
				f.utf8Len = 0
			}
			return
		}
		f.utf8Len = 0
		f.print(utf8.RuneError)
	}
	state := f.parser.State()
	if state == parser.GroundState {
		switch {
		case b >= 0xc2 && b <= 0xf4:
			f.utf8Bytes[0], f.utf8Len = b, 1
			return
		case b >= 0xa0:
			f.print(utf8.RuneError)
			return
		}
	}
	switch state {
	case parser.CsiEntryState, parser.CsiParamState, parser.CsiIntermediateState:
		if state == parser.CsiEntryState {
			f.csiBytes, f.csiDigits, f.csiBad = 0, 0, false
		}
		f.csiBytes = min(f.csiBytes+1, maxCSIBytes+1)
		if b >= '0' && b <= '9' {
			f.csiDigits = min(f.csiDigits+1, 5)
		} else if b == ';' || b == ':' {
			f.csiDigits = 0
		}
		f.csiBad = f.csiBad || f.csiBytes > maxCSIBytes || f.csiDigits > 4
	}
	f.parser.Advance(b)
}

func (f *outputFilter) print(r rune) {
	if unicode.IsControl(r) {
		return
	}
	if unicode.Is(unicode.Bidi_Control, r) {
		r = utf8.RuneError
	}
	if r < utf8.RuneSelf {
		f.finishText()
		f.textStart = len(f.buf)
	}
	f.buf = utf8.AppendRune(f.buf, r)
}

func (f *outputFilter) finishText() {
	if len(f.buf)-f.textStart <= maxClusterBytes {
		return
	}
	text := f.buf[f.textStart:]
	f.buf = f.buf[:f.textStart]
	for len(text) != 0 {
		cluster, _ := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		if len(cluster) == 0 {
			break
		}
		if len(cluster) > maxClusterBytes {
			_, size := utf8.DecodeRune(cluster)
			f.buf = append(f.buf, cluster[:size]...)
		} else {
			f.buf = append(f.buf, cluster...)
		}
		text = text[len(cluster):]
	}
	f.textStart = len(f.buf)
}

func (f *outputFilter) escape(cmd ansi.Cmd) {
	final, inter := cmd.Final(), cmd.Intermediate()
	if cmd.Prefix() != 0 || final < 0x30 || final > 0x7e {
		return
	}
	if final == '\\' && inter == 0 {
		return
	}
	f.finishText()
	f.buf = append(f.buf, '\x1b')
	if inter != 0 {
		f.buf = append(f.buf, inter)
	}
	f.buf = append(f.buf, final)
	f.textStart = len(f.buf)
}

func (f *outputFilter) csi(cmd ansi.Cmd, params ansi.Params) {
	prefix, inter, final := cmd.Prefix(), cmd.Intermediate(), cmd.Final()
	if f.csiBad || final == 'c' || final == 'n' || final == 'p' && inter == '$' {
		return
	}
	for _, p := range params {
		if p.Param(0) > maxCSIParam {
			return
		}
	}
	f.finishText()
	start := len(f.buf)
	f.buf = append(f.buf, '\x1b', '[')
	if prefix != 0 {
		f.buf = append(f.buf, prefix)
	}
	first := true
	sep := byte(';')
	for _, p := range params {
		n := p.Param(-1)
		// DEC in-band resize reporting sends input without a user action.
		if prefix == '?' && (final == 'h' || final == 'l') && n == 2048 {
			continue
		}
		if !first {
			f.buf = append(f.buf, sep)
		}
		first = false
		if n >= 0 {
			f.buf = strconv.AppendInt(f.buf, int64(n), 10)
		}
		sep = ';'
		if p.HasMore() {
			sep = ':'
		}
	}
	if first && len(params) > 0 {
		f.buf = f.buf[:start]
		return
	}
	if inter != 0 {
		f.buf = append(f.buf, inter)
	}
	f.buf = append(f.buf, final)
	f.textStart = len(f.buf)
}

func (f *outputFilter) osc(cmd int, data []byte) {
	// The renderer does not expose links or clipboard operations. Only
	// bounded, printable title and working directory metadata is forwarded.
	if (cmd != 0 && cmd != 1 && cmd != 2 && cmd != 7) || len(data) > maxMetadataBytes {
		return
	}
	key, value, ok := bytes.Cut(data, []byte{';'})
	if !ok || len(key) != 1 || key[0] != byte('0'+cmd) || !utf8.Valid(value) {
		return
	}
	for _, r := range string(value) {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return
		}
	}
	f.finishText()
	f.buf = append(f.buf, '\x1b', ']')
	f.buf = append(f.buf, data...)
	f.buf = append(f.buf, '\x1b', '\\')
	f.textStart = len(f.buf)
}
