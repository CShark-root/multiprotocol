package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"panel/internal/panel/routing"
	"panel/internal/panel/store"
	"panel/internal/panel/telegram"
	"panel/internal/panel/warp"
)

// The bot processes callbacks serially. Only the most recent confirmation
// can be applied, once, and only to the same snapshot that was shown.
type botChange struct {
	token, back string
	expiry      time.Time
	apply       func(context.Context) string
}

func (b *Bot) askChange(question, backTo string, apply func(context.Context) string) (string, telegram.Keyboard) {
	token := "confirm:" + randomToken(12)
	b.pending = &botChange{token, backTo, time.Now().Add(2 * time.Minute), apply}
	return question, telegram.Keyboard{{btn("Подтвердить", token), btn("Отмена", "cancel")}}
}

func (b *Bot) applyChange(ctx context.Context, data *string) string {
	p := b.pending
	if p == nil || p.token != *data || time.Now().After(p.expiry) {
		*data = "m"
		return "Запрос устарел"
	}
	b.pending = nil
	*data = p.back
	return p.apply(ctx)
}

func botStamp(v any) [32]byte {
	raw, _ := json.Marshal(v)
	return sha256.Sum256(raw)
}

func botPages(kb telegram.Keyboard, cmd string, page, last int) telegram.Keyboard {
	var row []telegram.Button
	if page > 0 {
		row = append(row, btn("‹", fmt.Sprintf("%s:%d", cmd, page-1)))
	}
	if page < last {
		row = append(row, btn("›", fmt.Sprintf("%s:%d", cmd, page+1)))
	}
	if len(row) > 0 {
		kb = append(kb, row)
	}
	return kb
}

func botLabel(title string, on bool) string {
	mark := "⚪ "
	if on {
		mark = "🟢 "
	}
	return mark + title
}

func (b *Bot) opsScreen(ctx context.Context, cmd, arg, extra string) (string, telegram.Keyboard) {
	unavailable := telegram.Keyboard{back("m")}
	if cmd == "err" {
		return b.errorsScreen(ctx, arg)
	}
	idx, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || idx < 0 {
		return "Неверная кнопка.", unavailable
	}
	if cmd == "plot" {
		return b.plotScreen(ctx, idx, extra)
	}
	if cmd == "ib" || cmd == "ibedit" || cmd == "pick" {
		if b.d.Inbounds == nil {
			return "Подключения недоступны.", unavailable
		}
		return b.connectionsScreen(ctx, cmd, idx, extra)
	}
	r := b.d.Routing
	if r == nil {
		return "Маршрутизация недоступна.", unavailable
	}
	s, err := r.Get(ctx)
	if err != nil {
		return "Не удалось прочитать маршруты.", unavailable
	}
	page := int(idx)
	const size = 7
	switch cmd {
	case "group", "priority":
		if idx >= int64(len(s.Groups)) {
			return "Группа не найдена.", telegram.Keyboard{back("rt:0")}
		}
		g := s.Groups[page]
		if cmd == "priority" {
			pos, err := strconv.Atoi(extra)
			if err != nil || pos < 1 || pos >= len(g.Members) || g.Strategy != "priority" {
				return "Порядок выходов изменился.", telegram.Keyboard{back("rt:0")}
			}
			stamp := botStamp(s)
			q := fmt.Sprintf("В группе <b>%s</b> использовать сначала <b>%s</b> вместо <b>%s</b>? Остальные выходы сохранят порядок.", esc(g.Name), esc(exitName(s, g.Members[pos])), esc(exitName(s, g.Members[0])))
			return b.askChange(q, fmt.Sprintf("group:%d", page), func(ctx context.Context) string {
				return r.botRoute(ctx, stamp, func(s *routing.Settings) {
					m := s.Groups[page].Members
					first := m[pos]
					copy(m[1:pos+1], m[:pos])
					m[0] = first
				})
			})
		}
		strategy := map[string]string{"priority": "По приоритету", "leastPing": "Минимальная задержка", "leastLoad": "Стабильный выход", "roundRobin": "По очереди"}
		var details strings.Builder
		fmt.Fprintf(&details, "<b>%s</b> · %s\n", esc(g.Name), strategy[g.Strategy])
		kb := telegram.Keyboard{{btn("Проверить с главного сервера", fmt.Sprintf("probe:%d:group", page))}}
		for i, m := range g.Members {
			name := exitName(s, m)
			fmt.Fprintf(&details, "\n%d. %s", i+1, esc(name))
			if i > 0 && g.Strategy == "priority" {
				kb = append(kb, []telegram.Button{btn("Сделать первым · "+name, fmt.Sprintf("priority:%d:%d", page, i))})
			}
		}
		fmt.Fprintf(&details, "\n\nЕсли все недоступны · %s", esc(exitName(s, g.Fallback)))
		return details.String(), append(kb, back("rt:0"))
	case "rules":
		last := max(0, (len(s.Rules)-1)/size)
		page = min(page, last)
		var kb telegram.Keyboard
		for i := page * size; i < min(len(s.Rules), (page+1)*size); i++ {
			rule := s.Rules[i]
			kb = append(kb, []telegram.Button{btn(botLabel(fmt.Sprintf("%d. %s → %s", i+1, rule.Name, exitName(s, rule.Outbound)), rule.Enabled), fmt.Sprintf("rule:%d", i))})
		}
		kb = botPages(kb, "rules", page, last)
		return fmt.Sprintf("<b>Свои правила · %d</b>\nВыберите правило, чтобы изменить его состояние.", len(s.Rules)), append(kb, back("rt:0"))
	case "mode", "rule":
		var question, backTo string
		stamp := botStamp(s)
		if cmd == "mode" {
			if s.WARP.Account == nil || s.Bridge.Port == 0 || idx > 1 {
				return "Сначала настройте WARP в панели.", telegram.Keyboard{back("rt:0")}
			}
			question = "Направлять через WARP весь трафик без совпадений с правилами?"
			if idx == 0 {
				question = "Оставить WARP только для правил? Остальной трафик может пойти напрямую."
			}
			backTo = "rt:0"
		} else {
			if page >= len(s.Rules) {
				return "Правило не найдено.", telegram.Keyboard{back("rules:0")}
			}
			rule := s.Rules[page]
			verb := "Включить"
			if rule.Enabled {
				verb = "Выключить"
			}
			question = fmt.Sprintf("%s правило <b>№%d %s</b> → %s?", verb, page+1, esc(rule.Name), esc(exitName(s, rule.Outbound)))
			question += "\nЕсли правило не сработает, трафик может пойти напрямую."
			backTo = fmt.Sprintf("rules:%d", page/size)
		}
		return b.askChange(question, backTo, func(ctx context.Context) string {
			return r.botRoute(ctx, stamp, func(s *routing.Settings) {
				if cmd == "rule" {
					s.Rules[page].Enabled = !s.Rules[page].Enabled
				} else if page == 0 {
					s.WARP.Mode = routing.WarpRules
				} else {
					s.WARP.Mode = routing.WarpAll
				}
			})
		})
	case "probe":
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		if extra == "group" {
			if idx >= int64(len(s.Groups)) {
				return "Группа не найдена.", telegram.Keyboard{back("rt:0")}
			}
			g := s.Groups[page]
			br := s.GroupBridges[g.ID]
			result := "Нет ответа через группу."
			if br.Port > 0 && br.User != "" && br.Password != "" {
				if tr, err := warp.Check(ctx, &br); err == nil {
					result = fmt.Sprintf("%s · %s · %d мс", esc(tr.IP), esc(tr.Country), tr.LatencyMs)
				}
			}
			return "<b>" + esc(g.Name) + "</b>\n" + result, telegram.Keyboard{back(fmt.Sprintf("group:%d", page))}
		}
		if idx == 0 {
			return "<b>WARP</b>\n" + esc(b.checkWarp(ctx)), telegram.Keyboard{back("rt:0")}
		}
		if idx > int64(len(s.Outbounds)) {
			return "Выход не найден.", telegram.Keyboard{back("rt:0")}
		}
		out := s.Outbounds[page-1]
		tr, err := r.CheckOutbound(ctx, out.ID)
		result := "Не удалось проверить выход с главного сервера."
		if err == nil {
			result = fmt.Sprintf("%s · %s · %d мс", esc(tr.IP), esc(tr.Country), tr.LatencyMs)
		}
		return "<b>" + esc(out.Name) + "</b>\n" + result, telegram.Keyboard{back(fmt.Sprintf("rt:%d", (page-1)/size))}
	}
	var msg strings.Builder
	mode := map[string]string{routing.WarpOff: "выключен", routing.WarpRules: "по правилам", routing.WarpAll: "для остального трафика"}[s.WARP.Mode]
	fmt.Fprintf(&msg, "<b>Маршрутизация</b>\nWARP · %s", mode)
	kb := telegram.Keyboard{{btn(fmt.Sprintf("Правила · %d", len(s.Rules)), "rules:0")}}
	for i, g := range s.Groups {
		kb = append(kb, []telegram.Button{btn("Группа · "+g.Name, fmt.Sprintf("group:%d", i))})
	}
	if acc := s.WARP.Account; acc != nil {
		transport := "WireGuard"
		if acc.Masque != "" {
			transport = "MASQUE"
		}
		msg.WriteString(" · " + transport)
		if s.WarpUsable() {
			kb = append(kb, []telegram.Button{btn("Проверить WARP", "probe:0")})
		}
		if s.WARP.Mode == routing.WarpAll {
			kb = append(kb, []telegram.Button{btn("Только по правилам", "mode:0")})
		} else {
			row := []telegram.Button{btn("По умолчанию через WARP", "mode:1")}
			if s.WARP.Mode == routing.WarpOff {
				row = append(row, btn("По правилам", "mode:0"))
			}
			kb = append(kb, row)
		}
	}
	if len(s.Outbounds) > 0 {
		msg.WriteString("\n\nПроверить выход с главного сервера")
	}
	last := max(0, (len(s.Outbounds)-1)/size)
	page = min(page, last)
	for i := page * size; i < min(len(s.Outbounds), (page+1)*size); i++ {
		kb = append(kb, []telegram.Button{btn("Проверить · "+s.Outbounds[i].Name, fmt.Sprintf("probe:%d", i+1))})
	}
	return msg.String(), append(botPages(kb, "rt", page, last), back("m"))
}

func exitName(s routing.Settings, id string) string {
	for _, g := range s.Groups {
		if id == routing.GroupPrefix+g.ID {
			return g.Name
		}
	}
	if id == routing.Alternate {
		return "Запасной WARP"
	}
	if name := map[string]string{"warp": "WARP", "direct": "Напрямую", "block": "Блокировать", "ipv4": "IPv4"}[id]; name != "" {
		return name
	}
	for _, o := range s.Outbounds {
		if routing.OutPrefix+o.ID == id {
			return o.Name
		}
	}
	return id
}

func (r *Routing) botRoute(ctx context.Context, stamp [32]byte, change func(*routing.Settings)) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.Get(ctx)
	if err != nil || botStamp(s) != stamp {
		return "Настройки изменились, откройте меню заново"
	}
	change(&s)
	if _, err := r.saveLocked(ctx, 0, s); err != nil {
		return "Не удалось сохранить. Проверьте настройки в панели"
	}
	return "Настройки сохранены"
}

func (b *Bot) connectionsScreen(ctx context.Context, cmd string, id int64, extra string) (string, telegram.Keyboard) {
	svc := b.d.Inbounds
	if cmd == "ibedit" {
		ib, err := svc.Get(ctx, id)
		if err != nil {
			return "Подключение не найдено.", telegram.Keyboard{back("ib:0")}
		}
		title := "Включить"
		if ib.Enabled {
			title = "Выключить"
		}
		node := "Главный"
		if ib.NodeID != 0 {
			n, err := svc.store.GetNode(ctx, ib.NodeID)
			if err != nil {
				return "Сервер не найден.", telegram.Keyboard{back("ib:0")}
			}
			node = n.Name
		}
		question := fmt.Sprintf("%s для всех пользователей <b>%s</b>?\n%s · %s · %s · порт %d\nИзменение может прервать активные соединения.", title, esc(ib.Remark), esc(node), esc(ib.Protocol), esc(ib.Transport), ib.Port)
		stamp := botStamp(ib)
		page, _ := strconv.ParseUint(extra, 10, 31)
		return b.askChange(question, fmt.Sprintf("ib:%d", page), func(ctx context.Context) string { return svc.botToggle(ctx, id, stamp) })
	}
	pick := cmd == "pick"
	if pick && (b.wiz == nil || b.wiz.name == "") {
		return "Начните заново через /new.", telegram.Keyboard{back("m")}
	}
	list, err := svc.List(ctx)
	if err != nil {
		return "Не удалось получить подключения.", telegram.Keyboard{back("m")}
	}
	msg := "<b>Подключения</b>\nВыберите подключение, чтобы включить или выключить его для всех."
	if pick {
		msg = "<b>Что добавить в подписку?</b>\nСкрытие не отзывает доступ по прямой ссылке. Новые подключения появятся автоматически."
	}
	if len(list) == 0 {
		msg = "\nПодключений пока нет."
	}
	const size = 8
	last := max(0, (len(list)-1)/size)
	page := min(int(id), last)
	var kb telegram.Keyboard
	for _, ib := range list[page*size : min(len(list), (page+1)*size)] {
		label := fmt.Sprintf("%s · %s · %d", ib.Remark, ib.Protocol, ib.Port)
		state, action := ib.Enabled, "ibedit"
		if pick {
			state, action = !slices.Contains(b.wiz.hidden, ib.ID), "hide"
			if !ib.Enabled {
				label += " · выключено"
			}
		}
		kb = append(kb, []telegram.Button{btn(botLabel(label, state), fmt.Sprintf("%s:%d:%d", action, ib.ID, page))})
	}
	kb = botPages(kb, cmd, page, last)
	if pick {
		return msg, append(kb, []telegram.Button{btn("Готово", "picked"), btn("Отмена", "nx")})
	}
	return msg, append(kb, back("m"))
}

func (s *Inbounds) botToggle(ctx context.Context, id int64, stamp [32]byte) string {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	ib, err := s.Get(ctx, id)
	if err != nil || stamp != botStamp(ib) {
		return "Подключение изменилось, повторите действие"
	}
	f := store.InboundFields{Remark: ib.Remark, Protocol: ib.Protocol, Transport: ib.Transport, Security: ib.Security, Port: ib.Port, Address: ib.Address, Settings: ib.Settings, Enabled: !ib.Enabled, NodeID: ib.NodeID, TestKit: ib.TestKit}
	if f.Enabled {
		for _, net := range Networks(f.Protocol) {
			if err := s.checkPort(ctx, f.Port, net, f.Protocol, f.NodeID, &ib); err != nil {
				return "Порт недоступен"
			}
		}
		if f.NodeID == 0 && slices.Contains(Networks(f.Protocol), "udp") && s.checkHopPorts(ctx, f, &ib) != nil {
			return "Конфликт UDP-портов"
		}
		if s.checkSharedSNI(ctx, f, &ib) != nil {
			return "Конфликт SNI"
		}
	}
	if _, err := s.store.UpdateInbound(ctx, id, f, s.now()); err != nil {
		return "Не удалось сохранить подключение"
	}
	writeAudit(ctx, s.store, s.now(), 0, "inbound.update", "inbound", id, map[string]bool{"enabled": f.Enabled})
	s.changed()
	if f.Enabled {
		return "Подключение включено"
	}
	return "Подключение выключено"
}
