package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"panel/internal/panel/store"
	"panel/internal/panel/telegram"
)

func (b *Bot) plotScreen(ctx context.Context, id int64, period string) (string, telegram.Keyboard) {
	name := "Главный"
	if id != 0 {
		node, err := b.d.Store.GetNode(ctx, id)
		if err != nil {
			return "Сервер не найден.", telegram.Keyboard{back("sv")}
		}
		name = node.Name
	}
	type interval struct {
		key, label string
		hours      int64
	}
	options := []interval{{"1", "1 ч", 1}, {"6", "6 ч", 6}, {"24", "Сутки", 24}, {"168", "7 дней", 168}, {"720", "30 дней", 720}}
	selected := options[0]
	var row []telegram.Button
	for _, o := range options {
		label := o.label
		if o.key == period {
			selected = o
			label = "✓ " + label
		}
		row = append(row, btn(label, fmt.Sprintf("plot:%d:%s", id, o.key)))
	}
	kb := telegram.Keyboard{row, back("sv")}
	const columns = 20
	to := time.Now().Truncate(time.Minute).Add(time.Minute).Unix()
	from := to - selected.hours*3600
	step := (to - from) / columns
	samples, err := b.d.Store.ServerHistory(ctx, id, from, to, step)
	if err != nil {
		return "Не удалось загрузить историю.", kb
	}
	var msg strings.Builder
	fmt.Fprintf(&msg, "<b>%s · %s</b>\n", esc(name), selected.label)
	if len(samples) == 0 {
		return msg.String() + "За этот период данных нет.", kb
	}
	series := [5][columns]*float64{}
	restarts := 0
	for _, v := range samples {
		j := (v.Start - from) / step
		if j < 0 || j >= columns {
			continue
		}
		restarts += v.Restarts
		for i, val := range []*float64{v.Load, v.Memory, v.Disk, v.RX, v.TX} {
			series[i][j] = val
		}
	}
	for i, label := range []string{"Нагрузка", "Память", "Диск", "Приём", "Передача"} {
		var top float64
		present := false
		for _, v := range series[i] {
			if v != nil {
				top = max(top, *v)
				present = true
			}
		}
		if !present {
			continue
		}
		value := fmt.Sprintf("%.1f%%", top)
		if i >= 3 {
			value = bitrate(top)
		}
		fmt.Fprintf(&msg, "\n%s · макс. %s\n<code>", label, value)
		for _, v := range series[i] {
			if v == nil {
				msg.WriteRune('·')
				continue
			}
			tick := 0
			if top > 0 {
				tick = int(7 * *v / top)
			}
			msg.WriteRune([]rune("▁▂▃▄▅▆▇█")[tick])
		}
		msg.WriteString("</code>\n")
	}
	fmt.Fprintf(&msg, "\nПерезагрузок по данным uptime — %d\n<i>Средние значения за %d мин. У каждого графика свой масштаб. Точки означают пропуски.</i>", restarts, step/60)
	return msg.String(), kb
}

// Logs can include credentials, IPs, domains and request payloads. Telegram
// only receives known categories, trusted source labels and local timestamps.
func botLogTitle(entry store.LogEntry) string {
	source := map[string]string{"xray": "Xray", "hysteria": "Hysteria", "singbox": "sing-box", "panel": "Панель"}[entry.Source]
	if source == "" {
		source = "Служба"
	}
	text := strings.ToLower(entry.Msg + " " + entry.Fields["err"] + " " + entry.Fields["error"])
	category := "Прочее"
	for _, v := range [][2]string{
		{"address already in use", "Порт занят"}, {"no route to host", "Нет маршрута"}, {"network is unreachable", "Сеть недоступна"},
		{"permission denied", "Нет прав"}, {"certificate", "Сертификат"}, {"tls handshake", "TLS"}, {"dns", "DNS"},
		{"connection refused", "Подключение отклонено"}, {"reset by peer", "Соединение сброшено"},
		{"timeout", "Таймаут"}, {"deadline exceeded", "Таймаут"}, {"context canceled", "Запрос отменён"},
		{"out of memory", "Недостаточно памяти"}, {"no space left", "Диск заполнен"}, {"failed to start", "Ошибка запуска"},
		{"invalid config", "Ошибка конфигурации"}, {"tcp error", "TCP"}, {"udp error", "UDP"},
	} {
		if strings.Contains(text, v[0]) {
			category = v[1]
			break
		}
	}
	return source + " · " + category
}

func (b *Bot) errorsScreen(ctx context.Context, arg string) (string, telegram.Keyboard) {
	source := map[string]string{"xray": "xray", "hysteria": "hysteria", "singbox": "singbox", "panel": "panel"}[arg]
	if source == "" {
		arg = "all"
	}
	kb := telegram.Keyboard{
		{btn("Xray", "err:xray"), btn("Hysteria", "err:hysteria"), btn("sing-box", "err:singbox")},
		{btn("Панель", "err:panel"), btn("Все", "err:all"), btn("Обновить", "err:"+arg)},
		{btn("🗺️ Маршруты", "rt:0"), btn("🌍 Серверы", "sv"), btn("Меню", "m")},
	}
	entries, err := b.d.Store.QueryLogs(ctx, store.LogFilter{MinLevel: "warn", Source: source, Limit: 100})
	if err != nil {
		return "Не удалось получить журнал.", kb
	}
	if source == "" {
		source = "все источники"
	}
	var msg strings.Builder
	fmt.Fprintf(&msg, "<b>Журнал · %s</b>\n", source)
	if len(entries) == 0 {
		return msg.String() + "Ошибок и предупреждений нет.", kb
	}
	fmt.Fprintf(&msg, "Последние записи · %d\n", len(entries))
	var order []string
	counts := map[string]int{}
	latest := map[string]time.Time{}
	for _, e := range entries {
		mark := "🟡"
		if e.Level == "error" {
			mark = "🔴"
		}
		key := mark + " " + botLogTitle(e)
		if counts[key] == 0 {
			order = append(order, key)
			latest[key] = e.TS
		}
		counts[key]++
	}
	for _, key := range order[:min(12, len(order))] {
		fmt.Fprintf(&msg, "\n%s · ×%d\n%s\n", key, counts[key], latest[key].Local().Format("02.01 15:04:05"))
	}
	msg.WriteString("\n<i>Сгруппировано по типу. Подробности и адреса доступны в журнале панели.</i>")
	return msg.String(), kb
}
