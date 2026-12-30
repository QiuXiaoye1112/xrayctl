package ui

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestDisplayWidthAndPadding(t *testing.T) {
	if got := DisplayWidth("abc"); got != 3 {
		t.Fatalf("DisplayWidth(abc) = %d", got)
	}
	if got := DisplayWidth("中文"); got != 4 {
		t.Fatalf("DisplayWidth(中文) = %d", got)
	}
	if got := DisplayWidth("\x1b[32mOK\x1b[0m"); got != 2 {
		t.Fatalf("DisplayWidth with ANSI = %d", got)
	}
	if got := PadRight("中文", 6); DisplayWidth(got) != 6 {
		t.Fatalf("PadRight width = %d (%q)", DisplayWidth(got), got)
	}
	if got := ClipCell("中文测试abc", 5); DisplayWidth(got) > 5 {
		t.Fatalf("ClipCell exceeded width 5: %q (%d)", got, DisplayWidth(got))
	}
}

func TestFormatBytesAndProgressBar(t *testing.T) {
	if got := FormatBytes(0); got != "0 B" {
		t.Fatalf("FormatBytes(0) = %q", got)
	}
	if got := FormatBytes(1024 * 1024 * 1024); !strings.Contains(got, "GB") && !strings.Contains(got, "GiB") {
		t.Fatalf("FormatBytes(1GiB) = %q", got)
	}
	bar := RenderProgressBar(50, 100)
	if bar == "" {
		t.Fatal("RenderProgressBar returned empty string")
	}
}

func TestChooseAndConfirm(t *testing.T) {
	var out bytes.Buffer
	term := &Terminal{In: strings.NewReader("2\ny\n"), Out: &out, Err: &out, NoColor: true}
	idx, err := term.Choose("选一项", "甲", "乙")
	if err != nil || idx != 2 {
		t.Fatalf("Choose = (%d, %v), want (2, nil)", idx, err)
	}
	ok, err := term.Confirm("确认？", false)
	if err != nil || !ok {
		t.Fatalf("Confirm = (%v, %v), want (true, nil)", ok, err)
	}
	yesTerm := &Terminal{In: strings.NewReader("\nn\nN\n"), Out: &out, Err: &out, NoColor: true}
	if ok, err := yesTerm.Confirm("确认？", true); err != nil || !ok {
		t.Fatalf("Confirm(defaultYes, Enter) = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := yesTerm.Confirm("确认？", true); err != nil || ok {
		t.Fatalf("Confirm(defaultYes, n) = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := yesTerm.Confirm("确认？", true); err != nil || ok {
		t.Fatalf("Confirm(defaultYes, N) = (%v, %v), want (false, nil)", ok, err)
	}
	eofTerm := &Terminal{In: strings.NewReader(""), Out: &out, Err: &out, NoColor: true}
	if _, err := eofTerm.Choose("选一项", "甲"); err != ErrCancelled {
		t.Fatalf("expected ErrCancelled on EOF, got %v", err)
	}
}

func TestClearScreen(t *testing.T) {
	var out bytes.Buffer
	term := Terminal{Out: &out, NoColor: true}
	term.ClearScreen()
	if out.Len() != 0 {
		t.Fatalf("unexpected clear on redirected output: %q", out.String())
	}
	term.IsTTY = true
	term.ClearScreen()
	if got := out.String(); got != "\x1b[H\x1b[2J\x1b[3J" {
		t.Fatalf("expected cursor home, screen clear and scrollback clear, got %q", got)
	}
}

func TestReportedError(t *testing.T) {
	if Reported(nil) != nil || IsReported(nil) {
		t.Fatal("nil error must stay nil and unreported")
	}
	if Reported(ErrCancelled) != ErrCancelled || IsReported(ErrCancelled) {
		t.Fatal("ErrCancelled must stay unchanged and unreported")
	}
	base := errors.New("boom")
	rep := Reported(base)
	if !IsReported(rep) {
		t.Fatal("expected IsReported(Reported(base)) == true")
	}
	if !errors.Is(rep, base) || rep.Error() != "boom" {
		t.Fatalf("Reported must preserve unwrap and message: %v", rep)
	}
	if rep2 := Reported(rep); rep2 != rep {
		t.Fatal("Reported should be idempotent")
	}
}

func TestPickerHasNoNavigation(t *testing.T) {
	var out bytes.Buffer
	term := &Terminal{In: strings.NewReader("0\n2\n"), Out: &out, Err: &out, NoColor: true}
	n, err := term.Choose("选择协议", "VLESS", "Hysteria2")
	if err != nil || n != 2 || strings.Contains(out.String(), "0)") || strings.Contains(out.String(), "返回") || !strings.Contains(out.String(), "无效选项") {
		t.Fatalf("%d %v %s", n, err, out.String())
	}
}
