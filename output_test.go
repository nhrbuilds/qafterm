package qafterm

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/vt"
)

func TestOutputFilterBoundsControlStrings(t *testing.T) {
	for _, prefix := range []string{"\x1b]2;", "\x1bPq", "\x1b_", "\x1b[", "\x9d2;", "\x1b^", "\x1bX"} {
		t.Run(fmt.Sprintf("%x", prefix), func(t *testing.T) {
			var f outputFilter
			if got := f.filter([]byte(prefix)); len(got) != 0 {
				t.Fatalf("forwarded control prefix: %q", got)
			}
			padding := bytes.Repeat([]byte{'9'}, 32<<10)
			for range 128 {
				if got := f.filter(padding); len(got) != 0 {
					t.Fatalf("forwarded unterminated payload: %d bytes", len(got))
				}
			}
			if got := string(f.filter([]byte("\x1b\\next"))); got != "next" {
				t.Fatalf("after terminator = %q", got)
			}
		})
	}
}

func TestOutputFilterHostControls(t *testing.T) {
	var f outputFilter
	for _, input := range []string{
		"\x1b]52;c;?\a", "\x1b]52;c;dGVzdA==\a", "\x1b]8;;https://example.invalid\x1b\\",
		"\x1b]8;;javascript:example\x1b\\", "\x1b]8;;https://example.invalid/\x01\a",
		"\x1b[c\x1b[>c\x1b[5n\x1b[6n\x1b[?6n\x1b[?25$p",
		"\x1b]10;?\a\x1b]11;?\a\x1b]12;?\a\x1b[?2048h",
		"\x1b]2;unsafe\u202e title\a", "\x1b]2;" + strings.Repeat("x", maxMetadataBytes) + "\a",
		"\x1b[9999999b",
		"\x1b[" + strings.Repeat("0", maxCSIBytes) + "31m",
	} {
		if got := string(f.filter([]byte(input))); got != "" {
			t.Errorf("control %q was forwarded as %q", input[:min(len(input), 40)], got)
		}
	}
	if got := string(f.filter([]byte("safe\u202e.txt\x1b[?25;2048l"))); got != "safe\ufffd.txt\x1b[?25l" {
		t.Errorf("text and supported mode = %q", got)
	}
	if got := string(f.filter([]byte("\x1b]2;safe title\a"))); got != "\x1b]2;safe title\x1b\\" {
		t.Errorf("normal title = %q", got)
	}
}

func TestFilteredTerminalRendering(t *testing.T) {
	s := &Session{emu: vt.NewSafeEmulator(40, 5), historyLimit: 10}
	t.Cleanup(func() { _ = s.emu.Close() })
	s.updateHistoryLimit(40)
	s.writeOutput([]byte("\x1b[1;3;4;7;31;48;2;1;2;3mA\x1b[0m\x1b[38;5;123mB\x1b[0m"))
	cells := s.Snapshot()[0]
	if a := cells[0]; a.Text != "A" || !a.Bold || !a.Italic || a.Underline != UnderlineSingle || !a.Reverse || a.FG != IndexedColor(1) || a.BG != RGBColor(1, 2, 3) {
		t.Fatalf("styled cell: %+v", a)
	}
	if cells[1].Text != "B" || cells[1].FG != IndexedColor(123) {
		t.Fatalf("indexed cell: %+v", cells[1])
	}
	s.writeOutput([]byte("\x1b[?1049hprogress 1%\rprogress 2%\r\n│中👩‍💻e\u0301"))
	rows := s.Snapshot()
	if !strings.HasPrefix(rowText(rows[0]), "progress 2%") || !strings.HasPrefix(rowText(rows[1]), "│中👩‍💻e\u0301") ||
		rows[1][1].Width != 2 || rows[1][3].Width != 2 {
		t.Fatalf("alternate screen: %q / %q", rowText(rows[0]), rowText(rows[1]))
	}
	s.writeOutput([]byte("\x1b[?1049l"))
	if got := rowText(s.Snapshot()[0]); !strings.HasPrefix(got, "AB") {
		t.Fatalf("main screen was not restored: %q", got)
	}
	s.writeOutput([]byte("\rX" + strings.Repeat("\u0301", 16000) + "done"))
	checkDamage(t, s, 0)
	if got := rowText(s.Snapshot()[0]); !strings.HasPrefix(got, "Xdone") {
		t.Fatalf("large grapheme did not recover: %.80q", got)
	}
}

func TestOutputFilterMalformedUTF8AndChunking(t *testing.T) {
	var f outputFilter
	if got := f.filter([]byte{0xf0}); len(got) != 0 {
		t.Fatalf("premature output: %q", got)
	}
	if got := string(f.filter([]byte("\x1b[31mred"))); got != "\ufffd\x1b[31mred" {
		t.Fatalf("malformed UTF-8 swallowed a color sequence: %q", got)
	}
	emoji := []byte("🙂")
	if got := f.filter(emoji[:2]); len(got) != 0 {
		t.Fatalf("premature output: %q", got)
	}
	if got := string(f.filter(emoji[2:])); got != "🙂" {
		t.Fatalf("split rune = %q", got)
	}
}

func TestOutputScrollbackLimit(t *testing.T) {
	for _, limit := range []int{0, 12} {
		s := &Session{emu: vt.NewSafeEmulator(40, 5), historyLimit: limit}
		s.updateHistoryLimit(40)
		line := []byte("bounded scrollback line\r\n")
		for range 20000 {
			s.writeOutput(line)
		}
		if s.ScrollbackLen() != limit || s.MaxScrollback() != limit {
			t.Errorf("history: %d lines, limit %d; want %d", s.ScrollbackLen(), s.MaxScrollback(), limit)
		}
		_ = s.emu.Close()
	}
}

func TestTerminalSizeLimits(t *testing.T) {
	for _, size := range [][2]int{{0, 24}, {-1, 24}, {24, -1}, {10000, 10000}, {1024, 1024}, {65537, 1}} {
		if err := new(Session).Resize(size[0], size[1]); err == nil {
			t.Errorf("accepted size %v", size)
		}
	}
	s := &Session{emu: vt.NewSafeEmulator(80, 24), historyLimit: defaultHistory}
	t.Cleanup(func() { _ = s.emu.Close() })
	s.updateHistoryLimit(80)
	s.updateHistoryLimit(500)
	s.updateHistoryLimit(100)
	if got := s.MaxScrollback(); got != 1000 {
		t.Fatalf("wide history budget = %d lines", got)
	}
}

func TestConcurrentOutputSnapshotResizeClose(t *testing.T) {
	s := startTestShell(t, "i=0; while [ $i -lt 1000 ]; do printf '\\033[6nline\\n'; i=$((i+1)); done")
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 100 {
			_ = s.Snapshot()
			_ = s.MaxScrollback()
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 100 {
			_ = s.Resize(40+i%3, 6+i%3)
		}
	}()
	select {
	case <-s.Done():
	case <-time.After(3 * time.Second):
		t.Error("output pump did not drain")
	}
	_ = s.Close()
	wg.Wait()
}

func FuzzFilteredOutput(f *testing.F) {
	for _, seed := range []string{"", "\x1b[999999999999999999P", "\x1bPq\x1b\\", "\x1b]2;hello\a", "a\xf0\x1b[1m", "\x1b[0;0r漢\u0301", "\x1b[?1049h\x1b[2J"} {
		f.Add([]byte(seed), uint8(1))
	}
	f.Fuzz(func(t *testing.T, data []byte, split uint8) {
		if len(data) > 16<<10 {
			t.Skip()
		}
		s := &Session{emu: vt.NewSafeEmulator(10, 5), historyLimit: 2}
		defer s.emu.Close()
		s.updateHistoryLimit(10)
		for len(data) > 0 {
			n := min(len(data), int(split)+1)
			s.writeOutput(data[:n])
			data = data[n:]
		}
		for _, row := range s.Snapshot() {
			for _, cell := range row {
				if len(cell.Text) > maxClusterBytes || !utf8.ValidString(cell.Text) {
					t.Fatalf("invalid cell: %.80q", cell.Text)
				}
			}
		}
	})
}
