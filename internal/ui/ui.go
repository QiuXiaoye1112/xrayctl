package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrCancelled is returned when the user cancels input via EOF or Ctrl+C/D.
var ErrCancelled = errors.New("input cancelled")

type reportedError struct{ err error }

func (e reportedError) Error() string { return e.err.Error() }
func (e reportedError) Unwrap() error { return e.err }

// Reported marks an error whose user-facing message has already been printed
// to the terminal so top-level CLI/menu boundaries preserve failure status
// without printing a duplicate error line.
func Reported(err error) error {
	if err == nil || errors.Is(err, ErrCancelled) || IsReported(err) {
		return err
	}
	return reportedError{err: err}
}

// IsReported reports whether err (or a wrapped error) was already displayed.
func IsReported(err error) bool {
	var r reportedError
	return errors.As(err, &r)
}

const (
	ansiRed    = "\033[31m"
	ansiGreen  = "\033[32m"
	ansiYellow = "\033[33m"
	ansiCyan   = "\033[36m"
	ansiBold   = "\033[1m"
	ansiDim    = "\033[2m"
	ansiReset  = "\033[0m"
)

// Terminal wraps all interactive input and formatted output so tests can inject
// buffers and control TTY/color modes cleanly.
type Terminal struct {
	Batch         *Batch
	field         string
	In            io.Reader
	Out           io.Writer
	Err           io.Writer
	IsTTY         bool
	NoColor       bool
	Crumb         string
	reader        *bufio.Reader
	InputCanceled bool
}

// NewDefault creates a Terminal bound to standard streams.
func NewDefault() *Terminal {
	inTTY := isCharDevice(os.Stdin)
	outTTY := isCharDevice(os.Stdout)
	noColor := os.Getenv("NO_COLOR") != ""
	return &Terminal{
		In:      os.Stdin,
		Out:     os.Stdout,
		Err:     os.Stderr,
		IsTTY:   inTTY && outTTY,
		NoColor: noColor || !outTTY,
	}
}

func isCharDevice(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func (t *Terminal) br() *bufio.Reader {
	if t.reader == nil {
		t.reader = bufio.NewReader(t.In)
	}
	return t.reader
}

func (t *Terminal) c(code string) string {
	if t.NoColor {
		return ""
	}
	return code
}

// Width returns the clamped terminal width (64..78, default 72).
func (t *Terminal) Width() int {
	if raw := os.Getenv("COLUMNS"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			if n < 64 {
				return 64
			}
			if n > 78 {
				return 78
			}
			return n
		}
	}
	return 72
}

// StripANSI removes ANSI escape sequences from s.
func StripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inEsc := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inEsc {
			if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') {
				inEsc = false
			}
			continue
		}
		if ch == '\033' && i+1 < len(s) && s[i+1] == '[' {
			inEsc = true
			i++
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// RuneWidth returns the display cell width of a rune (CJK/fullwidth = 2).
func RuneWidth(r rune) int {
	switch {
	case r == 0 || (r >= 0x0300 && r <= 0x036F):
		return 0
	case (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x20000 && r <= 0x2FFFD) ||
		(r >= 0x30000 && r <= 0x3FFFD):
		return 2
	default:
		return 1
	}
}

// DisplayWidth computes the visible terminal width ignoring ANSI escapes.
func DisplayWidth(s string) int {
	clean := StripANSI(s)
	w := 0
	for _, r := range clean {
		w += RuneWidth(r)
	}
	return w
}

// PadRight pads value on the right with spaces to reach targetWidth.
func PadRight(value string, targetWidth int) string {
	w := DisplayWidth(value)
	if w >= targetWidth {
		return value
	}
	return value + strings.Repeat(" ", targetWidth-w)
}

// PadLeft pads value on the left with spaces to reach targetWidth.
func PadLeft(value string, targetWidth int) string {
	w := DisplayWidth(value)
	if w >= targetWidth {
		return value
	}
	return strings.Repeat(" ", targetWidth-w) + value
}

// ClipCell truncates value with "..." if wider than targetWidth, then pads right.
func ClipCell(value string, targetWidth int) string {
	if DisplayWidth(value) <= targetWidth {
		return PadRight(value, targetWidth)
	}
	limit := targetWidth - 3
	if limit < 1 {
		limit = 1
	}
	var b strings.Builder
	used := 0
	clean := StripANSI(value)
	for _, r := range clean {
		rw := RuneWidth(r)
		if used+rw > limit {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	return PadRight(b.String()+"...", targetWidth)
}

// InboundTable sizes columns by display width, clipping only long tags.
// The last column holds a listen address or outbound and needs no padding.
func (t *Terminal) InboundTable(rows [][]string, tagLimit int) {
	if len(rows) == 0 {
		return
	}
	widths := make([]int, len(rows[0])-1)
	for _, row := range rows {
		for i := range widths {
			widths[i] = max(widths[i], DisplayWidth(row[i]))
		}
	}
	widths[0] = min(widths[0], tagLimit)
	for _, row := range rows {
		for i, width := range widths {
			fmt.Fprint(t.Out, "  ", ClipCell(row[i], width))
		}
		fmt.Fprintln(t.Out, "  "+row[len(widths)])
	}
}

// ClearScreen emits ANSI clear when running interactively.
func (t *Terminal) ClearScreen() {
	if t.IsTTY {
		// Match xterm clear: erase the screen, then any lines saved to scrollback.
		_, _ = io.WriteString(t.Out, "\033[H\033[2J\033[3J")
	}
}

// Rule prints a horizontal divider indented by indent spaces.
func (t *Terminal) Rule(indent int) {
	w := t.Width() - indent
	if w < 10 {
		w = 10
	}
	_, _ = fmt.Fprintf(t.Out, "%s%s%s%s\n",
		strings.Repeat(" ", indent),
		t.c(ansiDim), strings.Repeat("─", w), t.c(ansiReset))
}

// Heading prints a prominent section heading.
func (t *Terminal) Heading(title string) {
	_, _ = fmt.Fprintf(t.Out, "\n  %s%s%s\n", t.c(ansiBold+ansiCyan), title, t.c(ansiReset))
	t.Rule(2)
}

// Section prints a lightweight section title.
func (t *Terminal) Section(title string) {
	_, _ = fmt.Fprintf(t.Out, "\n  %s%s%s\n", t.c(ansiBold), title, t.c(ansiReset))
}

// Page renders a top-level menu header with optional breadcrumb.
func (t *Terminal) Page(title string) {
	if t.Crumb != "" {
		_, _ = fmt.Fprintf(t.Out, "\n  %s%s%s\n", t.c(ansiDim), t.Crumb, t.c(ansiReset))
	}
	_, _ = fmt.Fprintf(t.Out, "  %s%s%s\n", t.c(ansiBold+ansiCyan), title, t.c(ansiReset))
	t.Rule(2)
}

// CardOpen opens a bordered summary card.
func (t *Terminal) CardOpen(title string) {
	inner := t.Width() - 6
	if inner < 20 {
		inner = 20
	}
	fill := inner - DisplayWidth(title) - 2
	if fill < 1 {
		fill = 1
	}
	_, _ = fmt.Fprintf(t.Out, "\n  %s┌─ %s%s%s %s┐%s\n",
		t.c(ansiDim), t.c(ansiReset+ansiBold), title, t.c(ansiReset+ansiDim),
		strings.Repeat("─", fill), t.c(ansiReset))
}

// CardLine prints a line inside an open card.
func (t *Terminal) CardLine(text string) {
	_, _ = fmt.Fprintf(t.Out, "  %s│%s %s\n", t.c(ansiDim), t.c(ansiReset), text)
}

// CardKV prints a key-value pair inside an open card.
func (t *Terminal) CardKV(key, val string, keyWidth int) {
	if keyWidth <= 0 {
		keyWidth = 12
	}
	t.CardLine(fmt.Sprintf("%s%s%s  %s", t.c(ansiDim), PadRight(key, keyWidth), t.c(ansiReset), val))
}

// CardClose closes an open card.
func (t *Terminal) CardClose() {
	inner := t.Width() - 4
	if inner < 20 {
		inner = 20
	}
	_, _ = fmt.Fprintf(t.Out, "  %s└%s┘%s\n",
		t.c(ansiDim), strings.Repeat("─", inner), t.c(ansiReset))
}

// KV prints a key-value pair without a card border.
func (t *Terminal) KV(key, val string, keyWidth int) {
	if keyWidth <= 0 {
		keyWidth = 12
	}
	_, _ = fmt.Fprintf(t.Out, "  %s%s%s  %s\n", t.c(ansiDim), PadRight(key, keyWidth), t.c(ansiReset), val)
}

// Badge formats a colored status label.
func (t *Terminal) Badge(kind, text string) string {
	switch kind {
	case "ok":
		return t.c(ansiGreen) + "● " + text + t.c(ansiReset)
	case "warn":
		return t.c(ansiYellow) + "▲ " + text + t.c(ansiReset)
	case "err":
		return t.c(ansiRed) + "✗ " + text + t.c(ansiReset)
	default:
		return t.c(ansiDim) + "○ " + text + t.c(ansiReset)
	}
}

// StateBadge maps common Chinese runtime states to colored badges.
func (t *Terminal) StateBadge(state string) string {
	switch state {
	case "运行中", "已启用":
		return t.Badge("ok", state)
	case "已停止", "异常":
		return t.Badge("err", state)
	case "部分运行":
		return t.Badge("warn", state)
	default:
		return t.Badge("muted", state)
	}
}

// MenuGroup renders a menu category label.
func (t *Terminal) MenuGroup(label string) {
	_, _ = fmt.Fprintf(t.Out, "\n  %s%s%s\n", t.c(ansiDim), label, t.c(ansiReset))
}

// MenuItem renders a numbered menu item.
func (t *Terminal) MenuItem(num int, label string) {
	_, _ = fmt.Fprintf(t.Out, "    %s%d)%s %s\n", t.c(ansiCyan), num, t.c(ansiReset), label)
}

// MenuFooter renders the back/exit option.
func (t *Terminal) MenuFooter(label string) {
	_, _ = fmt.Fprintf(t.Out, "\n    %s0)%s %s\n\n", t.c(ansiDim), t.c(ansiReset), label)
}

// WizardStep renders a wizard step header.
func (t *Terminal) WizardStep(current int, total int, title string) {
	if total > 0 {
		_, _ = fmt.Fprintf(t.Out, "\n  %s[%d/%d]%s %s%s%s\n",
			t.c(ansiCyan), current, total, t.c(ansiReset), t.c(ansiBold), title, t.c(ansiReset))
	} else {
		_, _ = fmt.Fprintf(t.Out, "\n  %s[%d]%s %s%s%s\n",
			t.c(ansiCyan), current, t.c(ansiReset), t.c(ansiBold), title, t.c(ansiReset))
	}
}

// Step prints the beginning of a progress step.
func (t *Terminal) Step(current, total int, desc string) {
	_, _ = fmt.Fprintf(t.Out, "  %s[%d/%d]%s %s ... ",
		t.c(ansiDim), current, total, t.c(ansiReset), desc)
}

// StepDone finishes a progress step.
func (t *Terminal) StepDone(ok bool, note ...string) {
	suffix := ""
	if len(note) > 0 && note[0] != "" {
		suffix = " (" + note[0] + ")"
	}
	if ok {
		_, _ = fmt.Fprintf(t.Out, "%s✓%s%s\n", t.c(ansiGreen), t.c(ansiReset), suffix)
	} else {
		_, _ = fmt.Fprintf(t.Out, "%s✗%s%s\n", t.c(ansiRed), t.c(ansiReset), suffix)
	}
}

// Info logs an informational notice.
func (t *Terminal) Info(msg string, extra ...string) {
	_, _ = fmt.Fprintf(t.Out, "\n  %s信息 · %s%s\n", t.c(ansiGreen), msg, t.c(ansiReset))
	for _, line := range extra {
		if line != "" {
			_, _ = fmt.Fprintf(t.Out, "    %s\n", line)
		}
	}
}

// Warn logs a warning notice.
func (t *Terminal) Warn(msg string, extra ...string) {
	_, _ = fmt.Fprintf(t.Out, "\n  %s警告 · %s%s\n", t.c(ansiYellow), msg, t.c(ansiReset))
	for _, line := range extra {
		if line != "" {
			_, _ = fmt.Fprintf(t.Out, "    %s\n", line)
		}
	}
}

// Error logs an error notice to stderr.
func (t *Terminal) Error(msg string, extra ...string) {
	_, _ = fmt.Fprintf(t.Err, "\n  %s错误 · %s%s\n", t.c(ansiRed), msg, t.c(ansiReset))
	for _, line := range extra {
		if line != "" {
			_, _ = fmt.Fprintf(t.Err, "    %s\n", line)
		}
	}
}

// ReadLine reads a single line from In, stripping trailing \r\n.
func (t *Terminal) ReadLine(prompt string) (string, error) {
	if t.Batch != nil {
		return t.Answer(t.field)
	}
	if prompt != "" {
		_, _ = io.WriteString(t.Out, prompt)
	}
	line, err := t.br().ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && len(line) > 0 {
			return strings.TrimRight(line, "\r\n"), nil
		}
		t.InputCanceled = true
		return "", ErrCancelled
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// ReadPassword reads a line disabling TTY echo when stdin is a Linux terminal.
func (t *Terminal) ReadPassword(prompt string) (string, error) {
	if t.Batch != nil {
		return t.Answer(t.field)
	}
	if prompt != "" {
		_, _ = io.WriteString(t.Out, prompt)
	}
	if f, ok := t.In.(*os.File); ok && isCharDevice(f) {
		defer disableEcho(f, t.Out)()
	}
	return t.ReadLine("")
}

// Pause waits for Enter when running interactively.
func (t *Terminal) Pause() {
	if !t.IsTTY {
		return
	}
	_, _ = t.ReadLine("\n  按回车继续...")
}

// Choose accepts only 1-based options. Page navigation belongs to menus.
func (t *Terminal) Choose(title string, options ...string) (int, error) {
	if len(options) == 0 {
		return 0, ErrCancelled
	}
	if title != "" {
		t.Section(title)
	}
	for i, opt := range options {
		t.MenuItem(i+1, opt)
	}
	for {
		line, err := t.ReadLine("  请选择: ")
		if err != nil {
			return 0, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		n, err := strconv.Atoi(line)
		if err == nil && n >= 1 && n <= len(options) {
			return n, nil
		}
		t.Warn("无效选项。")
	}
}

// Confirm prompts a yes/no question with defaultYes determining Enter behavior.
func (t *Terminal) Confirm(prompt string, defaultYes bool) (bool, error) {
	if t.Batch != nil {
		if t.Batch.Yes {
			return true, nil
		}
		return false, fmt.Errorf("%s 需要 --yes", prompt)
	}
	hint := "[y/N]"
	if defaultYes {
		hint = "[Y/n]"
	}
	for {
		line, err := t.ReadLine(fmt.Sprintf("  %s %s: ", prompt, hint))
		if err != nil {
			return false, err
		}
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans == "" {
			return defaultYes, nil
		}
		switch ans {
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		default:
			t.Warn("请输入 y 或 n。")
		}
	}
}

// PromptValue prompts a non-empty value with an optional default.
func (t *Terminal) PromptValue(label, def string) (string, error) {
	if t.Batch != nil {
		var defaults []string
		if def != "" {
			defaults = []string{def}
		}
		v, err := t.Answer(t.field, defaults...)
		if err == nil && strings.TrimSpace(v) == "" {
			return "", fmt.Errorf("--%s 不能为空", t.field)
		}
		return strings.TrimSpace(v), err
	}
	for {
		prompt := fmt.Sprintf("  %s: ", label)
		if def != "" {
			prompt = fmt.Sprintf("  %s [%s]: ", label, def)
		}
		line, err := t.ReadLine(prompt)
		if err != nil {
			return "", err
		}
		val := strings.TrimSpace(line)
		if val == "" {
			val = def
		}
		if val != "" {
			return val, nil
		}
		t.Warn("输入不能为空。")
	}
}

// PromptOptionalValue prompts a value where empty input is allowed.
func (t *Terminal) PromptOptionalValue(label string) (string, error) {
	if t.Batch != nil {
		return t.Answer(t.field, "")
	}
	line, err := t.ReadLine(fmt.Sprintf("  %s: ", label))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// PromptOptionalPositiveInt prompts an optional positive integer (empty allowed).
func (t *Terminal) PromptOptionalPositiveInt(label string) (string, error) {
	for {
		val, err := t.PromptOptionalValue(label)
		if err != nil {
			return "", err
		}
		if val == "" {
			return "", nil
		}
		n, err := strconv.Atoi(val)
		if err == nil && n > 0 {
			return strconv.Itoa(n), nil
		}
		t.Warn("请输入正整数，或留空表示不限。")
	}
}

// PromptValidated prompts until validator returns true.
func (t *Terminal) PromptValidated(label, def string, validator func(string) bool, errMsg string) (string, error) {
	for {
		val, err := t.PromptValue(label, def)
		if err != nil {
			return "", err
		}
		if validator(val) {
			return val, nil
		}
		t.Warn(errMsg)
	}
}

// PromptSecret prompts a secret value (visible default shown in brackets when provided).
func (t *Terminal) PromptSecret(label, def string) (string, error) {
	if t.Batch != nil && t.field == "" {
		t = t.Field("password")
	}
	return t.PromptValue(label, def)
}

// PromptHiddenSecret prompts a secret without terminal echo.
func (t *Terminal) PromptHiddenSecret(label string) (string, error) {
	line, err := t.ReadPassword(fmt.Sprintf("  %s: ", label))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// RenderProgressBar returns a 10-cell progress bar and percentage string.
func RenderProgressBar(used, quota int64) string {
	if quota <= 0 {
		return "不限额度"
	}
	pct := used * 100 / quota
	if pct > 100 {
		pct = 100
	}
	if pct < 0 {
		pct = 0
	}
	fill := int(pct / 10)
	return fmt.Sprintf("%s%s %d%%", strings.Repeat("█", fill), strings.Repeat("░", 10-fill), pct)
}

// FormatBytes formats a byte count using binary units (B..PB).
func FormatBytes(bytes int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	val := float64(bytes)
	unit := 0
	for val >= 1024 && unit < len(units)-1 {
		val /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d %s", int64(val), units[0])
	}
	return fmt.Sprintf("%.2f %s", val, units[unit])
}

// RuneCount returns the UTF-8 rune count of s.
func RuneCount(s string) int {
	return utf8.RuneCountInString(s)
}
