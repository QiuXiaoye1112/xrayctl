package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Batch binds wizard fields by stable CLI keys, never by prompt text or order.
type Batch struct {
	Values map[string]string
	Yes    bool
	JSON   bool
	used   map[string]bool
}

func (t *Terminal) Field(key string) *Terminal {
	if t.Batch == nil {
		return t
	}
	copy := *t
	copy.field = key
	return &copy
}
func (t *Terminal) Has(key string) bool {
	if t.Batch == nil {
		return false
	}
	_, ok := t.Batch.Values[key]
	return ok
}
func (t *Terminal) Answer(key string, fallback ...string) (string, error) {
	b := t.Batch
	if b == nil || key == "" {
		return "", errors.New("非交互模式下缺少必需参数，无法进入交互菜单")
	}
	if b.used == nil {
		b.used = make(map[string]bool)
	}
	if b.used[key] {
		return "", fmt.Errorf("--%s 无效，请检查参数", key)
	}
	b.used[key] = true
	if v, ok := b.Values[key]; ok {
		return v, nil
	}
	if len(fallback) > 0 {
		return fallback[0], nil
	}
	return "", fmt.Errorf("缺少参数 --%s", key)
}
func (t *Terminal) CheckAnswers() error {
	if t.Batch == nil {
		return nil
	}
	var unused []string
	for k := range t.Batch.Values {
		if !t.Batch.used[k] {
			unused = append(unused, "--"+k)
		}
	}
	if len(unused) == 0 {
		return nil
	}
	slices.Sort(unused)
	return fmt.Errorf("当前操作不适用的参数：%s", strings.Join(unused, ", "))
}
func (t *Terminal) Select(key, title string, codes []string, labels ...string) (int, error) {
	if t.Batch == nil {
		return t.Choose(title, labels...)
	}
	v, err := t.Answer(key)
	if err != nil {
		return 0, err
	}
	if codes == nil {
		codes = labels
	}
	for i, c := range codes {
		if v == c {
			return i + 1, nil
		}
	}
	return 0, fmt.Errorf("--%s 可选值：%s", key, strings.Join(codes, ", "))
}
