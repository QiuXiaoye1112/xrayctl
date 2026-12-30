package traffic

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

// DefaultPeriod ignores stale period fields from versions that always
// accounted by calendar month, until the operator explicitly opts in.
func DefaultPeriod(doc map[string]any) (int, string) {
	p := jsonx.Map(doc, "period")
	day, _ := jsonx.Int(p, "day")
	clock, err := time.Parse("15:04:05", jsonx.String(p, "time"))
	if !jsonx.Bool(p, "configured") || day < 1 || day > 31 || err != nil {
		return 1, "00:00:00"
	}
	return day, clock.Format("15:04:05")
}

func defaultStart(doc map[string]any, now string) string {
	day, clock := DefaultPeriod(doc)
	return PeriodStart(now, day, clock)
}

// Legacy cycle keys could use different timestamps within a calendar month.
func cycleUsage(u map[string]any, start string) int64 {
	var total int64
	for key, value := range jsonx.Map(u, "cycles") {
		if len(key) >= 7 && key[:7] == start[:7] {
			n, _ := jsonx.ToInt64(value)
			total += n
		}
	}
	return total
}

func (m *Manager) EditDefaultPeriod() error {
	doc := jsonx.ReadObjectOrEmpty(m.Paths.TrafficFile)
	day, clock := DefaultPeriod(doc)
	m.Term.Info("适用于不限额用户和新建额度。保留本期用量，已有个人额度的重置时间不变。")
	m.Term.Info("当月没有指定日期时，在当月最后一天重置。")
	day, clock, err := m.resetSchedule(day, clock, "", "", true)
	if err != nil {
		return err
	}
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	doc, err = jsonx.ReadObject(m.Paths.TrafficFile)
	if os.IsNotExist(err) {
		doc = DefaultTrafficJSON()
		doc["enabled"] = false // Saving a schedule does not install the collector.
	} else if err != nil {
		return err
	}
	now := m.Now()
	oldStart := defaultStart(doc, now)
	newStart := PeriodStart(now, day, clock)
	for _, raw := range jsonx.Map(doc, "inbounds") {
		inb, _ := raw.(map[string]any)
		for _, item := range jsonx.Map(inb, "users") {
			u, _ := item.(map[string]any)
			if jsonx.Map(u, "cycles") != nil {
				u["cycles"] = map[string]any{newStart: cycleUsage(u, oldStart)}
			}
		}
	}
	doc["period"] = map[string]any{"configured": true, "day": day, "time": clock}
	if err := m.WriteTrafficAtomic(doc); err != nil {
		return err
	}
	next, _ := FirstCycleEnd(now, day, clock)
	m.Term.Info(fmt.Sprintf("默认重置时间已保存，下次重置：%s（服务器本地时间）", next))
	return nil
}

func (m *Manager) resetSchedule(oldDay int, oldTime, resetDayStr, resetTime string, prompt bool) (int, string, error) {
	var err error
	if resetDayStr == "" && prompt {
		resetDayStr, err = m.Term.PromptValidated("每月重置日期（1-31）", strconv.Itoa(oldDay), func(v string) bool {
			d, e := strconv.Atoi(v)
			return e == nil && d >= 1 && d <= 31
		}, "重置日期必须是 1-31，请重新输入。")
		if err != nil {
			return 0, "", err
		}
	}
	if resetDayStr == "" {
		resetDayStr = strconv.Itoa(oldDay)
	}
	resetDay, err := strconv.Atoi(resetDayStr)
	if err != nil || resetDay < 1 || resetDay > 31 {
		return 0, "", errors.New("重置日期无效。")
	}
	if resetTime == "" && prompt {
		resetTime, err = m.Term.PromptValidated("每月重置时间（HH:MM，服务器本地时间）", oldTime[:5], func(v string) bool {
			_, e := time.Parse("15:04", v)
			return e == nil
		}, "重置时间格式应为 HH:MM（如 00:00），请重新输入。")
		if err != nil {
			return 0, "", err
		}
	}
	if resetTime == "" {
		resetTime = oldTime[:5]
	}
	clock, err := time.Parse("15:04", resetTime)
	if err != nil {
		return 0, "", errors.New("重置时间无效。")
	}
	return resetDay, clock.Format("15:04:05"), nil
}

// PeriodTotal sums recorded user traffic across inbounds for the default
// cycle. Personal quota counters can cover different billing periods.
func PeriodTotal(doc map[string]any, now string) int64 {
	start := defaultStart(doc, now)
	var total int64
	for _, raw := range jsonx.Map(doc, "inbounds") {
		inb, _ := raw.(map[string]any)
		for _, record := range jsonx.Map(inb, "users") {
			user, _ := record.(map[string]any)
			used, _ := jsonx.Int64(jsonx.Map(user, "cycles"), start)
			total += used
		}
	}
	return total
}
