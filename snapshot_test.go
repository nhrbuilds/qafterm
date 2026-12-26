package qafterm

import (
	"slices"
	"testing"

	"github.com/charmbracelet/x/vt"
)

func writeScreen(t *testing.T, s *Session, data string) {
	t.Helper()
	if _, err := s.emu.Write([]byte(data)); err != nil {
		t.Fatalf("write to emulator: %v", err)
	}
}

func checkDamage(t *testing.T, s *Session, want ...int) {
	t.Helper()
	if got := s.Damage(); !slices.Equal(got, want) {
		t.Fatalf("Damage() = %v, want %v", got, want)
	}
}

func TestDamageVisualChanges(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after string
	}{
		{"bold", "0", "1"},
		{"faint", "0", "2"},
		{"italic", "0", "3"},
		{"blink", "0", "5"},
		{"reverse", "0", "7"},
		{"conceal", "0", "8"},
		{"strike", "0", "9"},
		{"underline single", "0", "4"},
		{"underline double", "4", "4:2"},
		{"underline curly", "4", "4:3"},
		{"underline dotted", "4", "4:4"},
		{"underline dashed", "4", "4:5"},
		{"foreground indexed", "38;5;100", "38;5;101"},
		{"foreground red", "38;2;11;22;33", "38;2;12;22;33"},
		{"foreground green", "38;2;11;22;33", "38;2;11;23;33"},
		{"foreground blue", "38;2;11;22;33", "38;2;11;22;34"},
		{"foreground to RGB", "38;5;100", "38;2;11;22;33"},
		{"foreground to default", "38;5;0", "39"},
		{"background indexed", "48;5;100", "48;5;101"},
		{"background red", "48;2;11;22;33", "48;2;12;22;33"},
		{"background green", "48;2;11;22;33", "48;2;11;23;33"},
		{"background blue", "48;2;11;22;33", "48;2;11;22;34"},
		{"background to RGB", "48;5;100", "48;2;11;22;33"},
		{"background to default", "48;5;0", "49"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Session{emu: vt.NewSafeEmulator(4, 3)}
			draw := func(sgr string) {
				writeScreen(t, s, "\x1b[2;1H\x1b[0m\x1b["+sgr+"mX")
			}
			draw(tc.before)
			s.Snapshot()
			draw(tc.before)
			checkDamage(t, s)

			draw(tc.after)
			checkDamage(t, s, 1)
			checkDamage(t, s, 1)

			s.Snapshot()
			checkDamage(t, s)
			draw(tc.before)
			checkDamage(t, s, 1)
		})
	}
}

func TestDamageRenderBaseline(t *testing.T) {
	s := &Session{emu: vt.NewSafeEmulator(4, 3)}
	checkDamage(t, s, 0, 1, 2)
	checkDamage(t, s, 0, 1, 2)
	rendered := s.Snapshot()
	checkDamage(t, s)
	rendered[0][0].Text = "caller edit"
	checkDamage(t, s)

	writeScreen(t, s, "\x1b[3;1H界")
	checkDamage(t, s, 2)
	writeScreen(t, s, "\x1b[1;1HA\x1b[2;1HB")
	checkDamage(t, s, 0, 1, 2)
	s.View(0)
	checkDamage(t, s)
	writeScreen(t, s, "\x1b[3;1HX")
	checkDamage(t, s, 2)
	writeScreen(t, s, "\x1b[3;1H界")
	checkDamage(t, s)
}

func TestDamageAfterScrolledView(t *testing.T) {
	s := &Session{emu: vt.NewSafeEmulator(4, 2)}
	s.emu.SetScrollbackSize(10)
	writeScreen(t, s, "A\r\nB\r\nC")
	s.Snapshot()
	checkDamage(t, s)

	scrolled := s.View(1)
	if scrolled[0][0].Text != "A" || scrolled[1][0].Text != "B" {
		t.Fatalf("View(1) = %q, %q; want history A above live row B", rowText(scrolled[0]), rowText(scrolled[1]))
	}
	checkDamage(t, s, 0, 1)
	s.View(0)
	checkDamage(t, s)
}
