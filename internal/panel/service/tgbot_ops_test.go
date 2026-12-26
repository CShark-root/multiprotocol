package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"panel/internal/nodeproto"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
	"panel/internal/panel/telegram"
)

func opsBot(t *testing.T) *Bot {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	events := NewEvents(st)
	return NewBot(BotDeps{Inbounds: NewInbounds(st, nil, 12345), Store: st, Users: NewUsers(st, nil), Notifier: NewNotifier(st, events, t.TempDir(), "host", log), Routing: NewRouting(st, events, t.TempDir(), nil, nil, log)})
}

func TestBotAgentConfirmation(t *testing.T) {
	b := opsBot(t)
	ctx := t.Context()
	b.d.Nodes = NewNodes(b.d.Store, NewEvents(b.d.Store), t.TempDir(), slog.Default())
	node, err := b.d.Store.CreateNode(ctx, "<vm>", "node.example", "hash", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cmd := "nu:" + itoa64(node.ID)
	text, kb := b.screen(ctx, cmd)
	htmlOK(t, cmd, text)
	action := kb[0][0].Data
	if msg := b.act(ctx, nil, TelegramSettings{}, &action); !strings.Contains(msg, "недоступен") {
		t.Fatal(msg)
	}
	b.d.Nodes.state(node.ID).seen = time.Now()
	_, kb = b.screen(ctx, cmd)
	action = kb[0][0].Data
	if msg := b.act(ctx, nil, TelegramSettings{}, &action); msg != "Команда отправлена" {
		t.Fatal(msg)
	}
	if got, _, err := b.d.Store.NextNodeCommand(ctx, node.ID); err != nil || got != nodeproto.CmdUpdateAgent {
		t.Fatal(got, err)
	}
}

func TestBotToggleAndPick(t *testing.T) {
	b := opsBot(t)
	ctx := t.Context()
	ib, err := b.d.Store.CreateInbound(ctx, store.InboundFields{Remark: "<one>", Protocol: "wireguard", Port: 34116, Enabled: true, TestKit: true, Settings: store.InboundSettings{WireGuardSeed: "secret"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	id := itoa64(ib.ID)
	_, kb := b.onText(ctx, "/connections")
	text, confirm := b.screen(ctx, kb[0][0].Data)
	htmlOK(t, "confirmation", text)
	if strings.Contains(text, "secret") || !strings.Contains(text, "&lt;one&gt;") {
		t.Fatal(text)
	}
	token := confirm[0][0].Data
	action := token
	if msg := b.act(ctx, nil, TelegramSettings{}, &action); msg != "Подключение выключено" {
		t.Fatal(msg)
	}
	b.act(ctx, nil, TelegramSettings{}, &token)
	current, err := b.d.Store.GetInbound(ctx, ib.ID)
	if err != nil || current.Enabled || !current.TestKit || current.Settings.WireGuardSeed != "secret" {
		t.Fatal("inbound data changed", err)
	}
	_, kb = b.screen(ctx, "ibedit:"+id+":0")
	b.pending.expiry = time.Now().Add(-time.Minute)
	action = kb[0][0].Data
	if msg := b.act(ctx, nil, TelegramSettings{}, &action); msg != "Запрос устарел" {
		t.Fatal(msg)
	}
	b.onText(ctx, "/new")
	b.onText(ctx, "phone")
	action = "nl:10"
	b.act(ctx, nil, TelegramSettings{}, &action)
	_, kb = b.screen(ctx, "pick:0")
	action = kb[0][0].Data
	b.act(ctx, nil, TelegramSettings{}, &action)
	if len(b.wiz.hidden) != 1 || b.wiz.hidden[0] != ib.ID {
		t.Fatal("selection lost")
	}
	action = "picked"
	b.act(ctx, nil, TelegramSettings{}, &action)
	if action != "nt" || b.wiz == nil {
		t.Fatal("picker prematurely created user")
	}
}

func TestBotRouteConfirmation(t *testing.T) {
	b := opsBot(t)
	ctx := t.Context()
	s := routing.Defaults()
	s.Groups = []routing.Group{{ID: "g1", Name: "Group <1>", Members: []string{routing.Direct, routing.IPv4}, Strategy: "priority", Fallback: routing.Block}}
	s.Rules = []routing.Rule{{ID: "rule1", Name: "Example", Enabled: true, Match: []string{"domain:example.org"}, Outbound: "group:g1"}}
	if _, err := b.d.Routing.Save(ctx, 0, s); err != nil {
		t.Fatal(err)
	}
	text, _ := b.screen(ctx, "group:0")
	htmlOK(t, "group", text)
	if !strings.Contains(text, "Group &lt;1&gt;") {
		t.Fatal(text)
	}
	_, kb := b.screen(ctx, "priority:0:1")
	action := kb[0][0].Data
	if msg := b.act(ctx, nil, TelegramSettings{}, &action); msg != "Настройки сохранены" {
		t.Fatal(msg)
	}
	s, _ = b.d.Routing.Get(ctx)
	if s.Groups[0].Members[0] != routing.IPv4 || s.Groups[0].Fallback != routing.Block {
		t.Fatal("priority not preserved")
	}
	_, kb = b.screen(ctx, "rule:0")
	action = kb[0][0].Data
	s.Rules[0].Name = "Changed"
	if _, err := b.d.Routing.Save(ctx, 0, s); err != nil {
		t.Fatal(err)
	}
	if msg := b.act(ctx, nil, TelegramSettings{}, &action); !strings.Contains(msg, "изменились") {
		t.Fatal(msg)
	}
	_, kb = b.screen(ctx, "rule:0")
	action = kb[0][0].Data
	if msg := b.act(ctx, nil, TelegramSettings{}, &action); msg != "Настройки сохранены" {
		t.Fatal(msg)
	}
	s, _ = b.d.Routing.Get(ctx)
	if s.Rules[0].Enabled || s.Rules[0].Name != "Changed" {
		t.Fatal("rule not disabled")
	}
	for _, cmd := range []string{"mode:1", "mode:7", "group:-1", "rules:900000000", "rule:22", "priority:0:-1", "priority:0:500", "probe:2:group", "ib:-1", "plot:0:bad", "rt:0"} {
		text, kb := b.screen(ctx, cmd)
		htmlOK(t, cmd, text)
		for _, row := range kb {
			for _, k := range row {
				if len(k.Data) > 64 || strings.HasPrefix(k.Data, "confirm:") {
					t.Fatalf("unexpected callback %s %s", cmd, k.Data)
				}
			}
		}
	}
}

func TestBotHistoryAndErrors(t *testing.T) {
	b := opsBot(t)
	ctx := t.Context()
	now := time.Now()
	v := 23.4
	if err := b.d.Store.SaveServerSamples(ctx, now, []store.ServerSample{{ServerMetrics: store.ServerMetrics{Load: &v}}}); err != nil {
		t.Fatal(err)
	}
	text, _ := b.screen(ctx, "plot:0:1")
	if !strings.Contains(text, "23.4%") || !strings.Contains(text, "···") || strings.Contains(text, "Диск") {
		t.Fatal(text)
	}
	entry := store.LogEntry{TS: now, Source: "xray", Level: "error", Msg: "dns error https://secret.example", Fields: map[string]string{"err": "private"}}
	if err := b.d.Store.InsertLogs(ctx, []store.LogEntry{entry, entry}); err != nil {
		t.Fatal(err)
	}
	text, _ = b.onText(ctx, "/errors")
	if !strings.Contains(text, "DNS · ×2") || strings.Contains(text, "secret") || strings.Contains(text, "private") {
		t.Fatal(text)
	}
}

type repeatSender struct {
	sent, edited int
	deleted      bool
}

func (b *repeatSender) SendMenu(_ context.Context, _ int64, _ string, _ telegram.Keyboard) (int64, error) {
	b.sent++
	return int64(b.sent), nil
}
func (b *repeatSender) EditMenu(_ context.Context, _ int64, id int64, _ string, _ telegram.Keyboard) error {
	if b.deleted {
		return errors.New("deleted")
	}
	if id != int64(b.sent) {
		return fmt.Errorf("wrong id %d", id)
	}
	b.edited++
	return nil
}
func TestBotMergeRepeatedAlerts(t *testing.T) {
	n := &Notifier{}
	bot := &repeatSender{}
	s := TelegramSettings{ChatID: 42}
	now := time.Now()
	send := func(typ string) {
		if err := n.sendNotice(t.Context(), bot, s, typ, "alert", nil, now); err != nil {
			t.Fatal(err)
		}
	}
	send(EventCoreDown)
	send(EventCoreDown)
	if bot.edited != 1 || bot.sent != 1 {
		t.Fatal("repeat not grouped")
	}
	bot.deleted = true
	send(EventCoreDown)
	bot.deleted = false
	now = now.Add(6 * time.Minute)
	send(EventCoreDown)
	s.ChatID = 43
	send(EventCoreDown)
	send(EventLoginFailed)
	send(EventLoginFailed)
	if bot.sent != 6 || bot.edited != 1 {
		t.Fatalf("%+v", bot)
	}
}
